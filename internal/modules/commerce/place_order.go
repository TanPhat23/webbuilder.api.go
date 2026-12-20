package commerce

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/modules/payments"
)

const (
	maxOrderItems   = 50
	maxOrderItemQty = 1000
)

var (
	// ErrInvalidAction means the action request is malformed or the app's schema lacks the required tables/columns.
	ErrInvalidAction = errors.New("commerce: invalid action request")
	// ErrProductNotFound means one or more requested products do not exist.
	ErrProductNotFound = errors.New("commerce: product not found")
	// ErrInsufficientStock means a product does not have enough stock for the requested quantity.
	ErrInsufficientStock = errors.New("commerce: insufficient stock")
)

// StockError carries details about the product that ran out of stock.
type StockError struct {
	ProductID   string
	ProductName string
	Available   int64
	Requested   int64
}

func (e *StockError) Error() string {
	return fmt.Sprintf("insufficient stock for %q (requested %d, available %d)", e.ProductName, e.Requested, e.Available)
}

func (e *StockError) Unwrap() error { return ErrInsufficientStock }

// OrderItemInput is one line requested by the shopper. Prices are never accepted from the client.
type OrderItemInput struct {
	ProductID string `json:"product_id"`
	Quantity  int64  `json:"quantity"`
}

// PlaceOrderInput is the payload for the transactional place-order server action.
type PlaceOrderInput struct {
	CustomerName    string           `json:"customer_name"`
	Email           string           `json:"email"`
	Phone           string           `json:"phone,omitempty"`
	ShippingAddress string           `json:"shipping_address"`
	Note            string           `json:"note,omitempty"`
	Items           []OrderItemInput `json:"items"`
	PaymentProvider string           `json:"payment_provider,omitempty"`
	ReturnURL       string           `json:"return_url,omitempty"`
	CancelURL       string           `json:"cancel_url,omitempty"`
}

// PlaceOrderResult is the outcome of a PlaceOrder server action.
type PlaceOrderResult struct {
	Order   appdata.Row               `json:"order"`
	Items   []appdata.Row             `json:"items"`
	Payment *payments.PaymentLinkInfo `json:"payment,omitempty"`
}

// Service implements transactional commerce actions over appdata and payments.
type Service struct {
	AppData  appdata.Runner
	Payments payments.LinkCreator
}

// NewService constructs a commerce Service.
func NewService(appData appdata.Runner, paymentLinks payments.LinkCreator) *Service {
	return &Service{
		AppData:  appData,
		Payments: paymentLinks,
	}
}

type lockedProduct struct {
	ID    string
	Name  string
	Price int64
	Stock int64
}

func validatePlaceOrderInput(in PlaceOrderInput) (PlaceOrderInput, map[string]int64, []string, error) {
	in.CustomerName = strings.TrimSpace(in.CustomerName)
	in.Email = strings.TrimSpace(in.Email)
	in.Phone = strings.TrimSpace(in.Phone)
	in.ShippingAddress = strings.TrimSpace(in.ShippingAddress)
	in.Note = strings.TrimSpace(in.Note)
	in.PaymentProvider = strings.ToLower(strings.TrimSpace(in.PaymentProvider))
	in.ReturnURL = strings.TrimSpace(in.ReturnURL)
	in.CancelURL = strings.TrimSpace(in.CancelURL)

	if in.CustomerName == "" {
		return in, nil, nil, fmt.Errorf("%w: customer_name is required", ErrInvalidAction)
	}
	if in.Email == "" || !strings.Contains(in.Email, "@") {
		return in, nil, nil, fmt.Errorf("%w: a valid email is required", ErrInvalidAction)
	}
	if in.ShippingAddress == "" {
		return in, nil, nil, fmt.Errorf("%w: shipping_address is required", ErrInvalidAction)
	}
	if len(in.Items) == 0 {
		return in, nil, nil, fmt.Errorf("%w: at least one item is required", ErrInvalidAction)
	}
	if len(in.Items) > maxOrderItems {
		return in, nil, nil, fmt.Errorf("%w: at most %d items per order", ErrInvalidAction, maxOrderItems)
	}
	if in.PaymentProvider != "" && in.PaymentProvider != payments.ProviderPayOS {
		return in, nil, nil, fmt.Errorf("%w: unsupported payment_provider %q", ErrInvalidAction, in.PaymentProvider)
	}
	if in.PaymentProvider == payments.ProviderPayOS && (in.ReturnURL == "" || in.CancelURL == "") {
		return in, nil, nil, fmt.Errorf("%w: return_url and cancel_url are required for payos", ErrInvalidAction)
	}

	qtyByProduct := make(map[string]int64, len(in.Items))
	for _, item := range in.Items {
		pid := strings.TrimSpace(item.ProductID)
		if _, err := uuid.Parse(pid); err != nil {
			return in, nil, nil, fmt.Errorf("%w: invalid product_id %q", ErrInvalidAction, item.ProductID)
		}
		if item.Quantity < 1 || item.Quantity > maxOrderItemQty {
			return in, nil, nil, fmt.Errorf("%w: quantity must be between 1 and %d", ErrInvalidAction, maxOrderItemQty)
		}
		next := qtyByProduct[pid] + item.Quantity
		if next > maxOrderItemQty {
			return in, nil, nil, fmt.Errorf("%w: total quantity for product %s exceeds %d", ErrInvalidAction, pid, maxOrderItemQty)
		}
		qtyByProduct[pid] = next
	}

	ids := make([]string, 0, len(qtyByProduct))
	for id := range qtyByProduct {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return in, qtyByProduct, ids, nil
}

func requireShopTables(s appdata.Schema) (hasStock, hasPhone, hasNote bool, err error) {
	products, err := s.TableByName("products")
	if err != nil {
		return false, false, false, fmt.Errorf("%w: this app does not have a products table", ErrInvalidAction)
	}
	for _, col := range []string{"name", "price"} {
		if !products.HasColumn(col) {
			return false, false, false, fmt.Errorf("%w: products table requires a %s column", ErrInvalidAction, col)
		}
	}
	hasStock = products.HasColumn("stock")

	orders, err := s.TableByName("orders")
	if err != nil {
		return false, false, false, fmt.Errorf("%w: this app does not have an orders table", ErrInvalidAction)
	}
	for _, col := range []string{"customer_name", "email", "shipping_address", "total", "status"} {
		if !orders.HasColumn(col) {
			return false, false, false, fmt.Errorf("%w: orders table requires a %s column", ErrInvalidAction, col)
		}
	}
	hasPhone = orders.HasColumn("phone")
	hasNote = orders.HasColumn("note")

	orderItems, err := s.TableByName("order_items")
	if err != nil {
		return false, false, false, fmt.Errorf("%w: this app does not have an order_items table", ErrInvalidAction)
	}
	for _, col := range []string{"order_id", "product_id", "product_name", "unit_price", "quantity"} {
		if !orderItems.HasColumn(col) {
			return false, false, false, fmt.Errorf("%w: order_items table requires a %s column", ErrInvalidAction, col)
		}
	}
	return hasStock, hasPhone, hasNote, nil
}

// PlaceOrder atomically validates products, locks & decrements stock, computes authoritative prices
// from the database, inserts the order and its line items, and optionally generates a payment link.
// Both signed-in customers and guests can place orders; owner_id is set to sess.UserID.
func (s *Service) PlaceOrder(ctx context.Context, projectID string, sess appdata.Session, input PlaceOrderInput) (PlaceOrderResult, error) {
	if s == nil || s.AppData == nil {
		return PlaceOrderResult{}, errors.New("commerce: appdata runner is not configured")
	}
	in, qtyByProduct, productIDs, err := validatePlaceOrderInput(input)
	if err != nil {
		return PlaceOrderResult{}, err
	}
	st, err := s.AppData.Stored(ctx, projectID)
	if err != nil {
		return PlaceOrderResult{}, err
	}
	hasStock, hasPhone, hasNote, err := requireShopTables(st.Schema)
	if err != nil {
		return PlaceOrderResult{}, err
	}

	// If payOS is requested, verify credentials exist before mutating stock/orders.
	if in.PaymentProvider == payments.ProviderPayOS {
		if s.Payments == nil {
			return PlaceOrderResult{}, payments.ErrPaymentNotConfigured
		}
		if err := s.Payments.EnsureConfigured(ctx, projectID, payments.ProviderPayOS); err != nil {
			return PlaceOrderResult{}, err
		}
	}

	schemaName := appdata.SchemaName(projectID)
	// Trusted server action runs under the app's own isolated role with IsBuilder=true so it can
	// lock products, decrement stock, and allow guest checkout while keeping tenant isolation.
	actionSess := appdata.Session{UserID: sess.UserID, Roles: sess.Roles, IsBuilder: true}

	var result PlaceOrderResult
	var computedTotal int64

	err = s.AppData.WithAppTx(ctx, projectID, actionSess, func(tx *gorm.DB) error {
		found, total, err := lockAndPriceProducts(tx, schemaName, hasStock, productIDs, qtyByProduct)
		if err != nil {
			return err
		}
		computedTotal = total

		if hasStock {
			if err := decrementStock(tx, schemaName, productIDs, qtyByProduct); err != nil {
				return err
			}
		}

		res, err := insertOrderWithItems(tx, schemaName, st.Schema, in, sess.UserID, hasPhone, hasNote, total, productIDs, found, qtyByProduct)
		if err != nil {
			return err
		}
		result = res
		return nil
	})
	if err != nil {
		return PlaceOrderResult{}, err
	}

	if in.PaymentProvider == payments.ProviderPayOS && computedTotal > 0 {
		orderID, _ := result.Order["id"].(string)
		link, err := s.Payments.CreateOrderPaymentLink(ctx, payments.CreateOrderPaymentRequest{
			ProjectID: projectID,
			OrderID:   orderID,
			Amount:    computedTotal,
			Provider:  payments.ProviderPayOS,
			ReturnURL: in.ReturnURL,
			CancelURL: in.CancelURL,
		})
		if err != nil {
			return result, err
		}
		result.Payment = &link
	}

	return result, nil
}

func lockAndPriceProducts(
	tx *gorm.DB,
	schemaName string,
	hasStock bool,
	productIDs []string,
	qtyByProduct map[string]int64,
) (map[string]lockedProduct, int64, error) {
	placeholders := make([]string, len(productIDs))
	args := make([]any, len(productIDs))
	for i, id := range productIDs {
		placeholders[i] = "?"
		args[i] = id
	}

	stockExpr := "0::bigint"
	if hasStock {
		stockExpr = `COALESCE("stock", 0)::bigint`
	}
	selectSQL := fmt.Sprintf(
		`SELECT "id"::text, "name"::text, "price"::bigint, %s FROM %s WHERE "id" IN (%s) ORDER BY "id" FOR UPDATE`,
		stockExpr,
		appdata.Qualified(schemaName, "products"),
		strings.Join(placeholders, ", "),
	)

	rows, err := tx.Raw(selectSQL, args...).Rows()
	if err != nil {
		return nil, 0, err
	}
	found := make(map[string]lockedProduct, len(productIDs))
	for rows.Next() {
		var p lockedProduct
		if err := rows.Scan(&p.ID, &p.Name, &p.Price, &p.Stock); err != nil {
			rows.Close()
			return nil, 0, err
		}
		found[p.ID] = p
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()

	var total int64
	for _, pid := range productIDs {
		p, ok := found[pid]
		if !ok {
			return nil, 0, fmt.Errorf("%w: %s", ErrProductNotFound, pid)
		}
		qty := qtyByProduct[pid]
		if hasStock && p.Stock < qty {
			return nil, 0, &StockError{
				ProductID:   p.ID,
				ProductName: p.Name,
				Available:   p.Stock,
				Requested:   qty,
			}
		}
		if p.Price < 0 {
			return nil, 0, fmt.Errorf("%w: product %q has a negative price", ErrInvalidAction, p.Name)
		}
		if p.Price > 0 && qty > math.MaxInt64/p.Price {
			return nil, 0, fmt.Errorf("%w: order total overflows", ErrInvalidAction)
		}
		lineTotal := p.Price * qty
		if total > math.MaxInt64-lineTotal {
			return nil, 0, fmt.Errorf("%w: order total overflows", ErrInvalidAction)
		}
		total += lineTotal
	}
	return found, total, nil
}

func decrementStock(
	tx *gorm.DB,
	schemaName string,
	productIDs []string,
	qtyByProduct map[string]int64,
) error {
	updateStockSQL := fmt.Sprintf(
		`UPDATE %s SET "stock" = "stock" - ?, "updated_at" = now() WHERE "id" = ?`,
		appdata.Qualified(schemaName, "products"),
	)
	for _, pid := range productIDs {
		if err := tx.Exec(updateStockSQL, qtyByProduct[pid], pid).Error; err != nil {
			return err
		}
	}
	return nil
}

func insertOrderWithItems(
	tx *gorm.DB,
	schemaName string,
	schema appdata.Schema,
	in PlaceOrderInput,
	userID string,
	hasPhone, hasNote bool,
	total int64,
	productIDs []string,
	found map[string]lockedProduct,
	qtyByProduct map[string]int64,
) (PlaceOrderResult, error) {
	orderValues := map[string]any{
		"customer_name":    in.CustomerName,
		"email":            in.Email,
		"shipping_address": in.ShippingAddress,
		"status":           "pending",
		"total":            total,
	}
	if hasPhone && in.Phone != "" {
		orderValues["phone"] = in.Phone
	}
	if hasNote && in.Note != "" {
		orderValues["note"] = in.Note
	}
	orderQ, err := appdata.CompileInsert(schemaName, schema, "orders", orderValues, userID)
	if err != nil {
		return PlaceOrderResult{}, err
	}
	orderRows, err := appdata.RunMutation(tx, orderQ)
	if err != nil {
		return PlaceOrderResult{}, err
	}
	if len(orderRows) != 1 {
		return PlaceOrderResult{}, appdata.ErrNotPermitted
	}
	orderRow := orderRows[0]
	orderID, _ := orderRow["id"].(string)

	itemRows := make([]appdata.Row, 0, len(productIDs))
	for _, pid := range productIDs {
		p := found[pid]
		lineQ, err := appdata.CompileInsert(schemaName, schema, "order_items", map[string]any{
			"order_id":     orderID,
			"product_id":   p.ID,
			"product_name": p.Name,
			"unit_price":   p.Price,
			"quantity":     qtyByProduct[pid],
		}, userID)
		if err != nil {
			return PlaceOrderResult{}, err
		}
		saved, err := appdata.RunMutation(tx, lineQ)
		if err != nil {
			return PlaceOrderResult{}, err
		}
		if len(saved) != 1 {
			return PlaceOrderResult{}, appdata.ErrNotPermitted
		}
		itemRows = append(itemRows, saved[0])
	}

	return PlaceOrderResult{Order: orderRow, Items: itemRows}, nil
}
