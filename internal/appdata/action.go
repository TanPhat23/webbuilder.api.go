package appdata

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	maxOrderItems       = 50
	maxOrderItemQty     = 1000
	maxPayOSOrderCode   = int64(9007199254740991) // JS Number.MAX_SAFE_INTEGER
	maxPayOSDescription = 25
)

var (
	// ErrInvalidAction means the action request is malformed or the app's schema lacks the required tables/columns.
	ErrInvalidAction = errors.New("appdata: invalid action request")
	// ErrProductNotFound means one or more requested products do not exist.
	ErrProductNotFound = errors.New("appdata: product not found")
	// ErrInsufficientStock means a product does not have enough stock for the requested quantity.
	ErrInsufficientStock = errors.New("appdata: insufficient stock")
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

// PaymentLinkInfo is returned alongside an order when a payment provider link was generated.
type PaymentLinkInfo struct {
	Provider    string `json:"provider"`
	OrderCode   int64  `json:"orderCode"`
	CheckoutURL string `json:"checkoutUrl"`
	QRCode      string `json:"qrCode,omitempty"`
}

// PlaceOrderResult is the outcome of a PlaceOrder server action.
type PlaceOrderResult struct {
	Order   Row              `json:"order"`
	Items   []Row            `json:"items"`
	Payment *PaymentLinkInfo `json:"payment,omitempty"`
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
	if in.PaymentProvider != "" && in.PaymentProvider != "payos" {
		return in, nil, nil, fmt.Errorf("%w: unsupported payment_provider %q", ErrInvalidAction, in.PaymentProvider)
	}
	if in.PaymentProvider == "payos" && (in.ReturnURL == "" || in.CancelURL == "") {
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

func requireShopTables(s Schema) (hasStock, hasPhone, hasNote bool, err error) {
	products, err := s.tableByName("products")
	if err != nil {
		return false, false, false, fmt.Errorf("%w: this app does not have a products table", ErrInvalidAction)
	}
	if _, err := products.resolve("name"); err != nil {
		return false, false, false, fmt.Errorf("%w: products table requires a name column", ErrInvalidAction)
	}
	if _, err := products.resolve("price"); err != nil {
		return false, false, false, fmt.Errorf("%w: products table requires a price column", ErrInvalidAction)
	}
	if _, err := products.resolve("stock"); err == nil {
		hasStock = true
	}

	orders, err := s.tableByName("orders")
	if err != nil {
		return false, false, false, fmt.Errorf("%w: this app does not have an orders table", ErrInvalidAction)
	}
	for _, col := range []string{"customer_name", "email", "shipping_address", "total", "status"} {
		if _, err := orders.resolve(col); err != nil {
			return false, false, false, fmt.Errorf("%w: orders table requires a %s column", ErrInvalidAction, col)
		}
	}
	if _, err := orders.resolve("phone"); err == nil {
		hasPhone = true
	}
	if _, err := orders.resolve("note"); err == nil {
		hasNote = true
	}

	orderItems, err := s.tableByName("order_items")
	if err != nil {
		return false, false, false, fmt.Errorf("%w: this app does not have an order_items table", ErrInvalidAction)
	}
	for _, col := range []string{"order_id", "product_id", "product_name", "unit_price", "quantity"} {
		if _, err := orderItems.resolve(col); err != nil {
			return false, false, false, fmt.Errorf("%w: order_items table requires a %s column", ErrInvalidAction, col)
		}
	}
	return hasStock, hasPhone, hasNote, nil
}

// PlaceOrder atomically validates products, locks & decrements stock, computes authoritative prices
// from the database, inserts the order and its line items, and optionally generates a payment link.
// Both signed-in customers and guests can place orders; owner_id is set to sess.UserID.
func (s *Service) PlaceOrder(ctx context.Context, projectID string, sess Session, input PlaceOrderInput) (PlaceOrderResult, error) {
	in, qtyByProduct, productIDs, err := validatePlaceOrderInput(input)
	if err != nil {
		return PlaceOrderResult{}, err
	}
	st, err := s.Stored(ctx, projectID)
	if err != nil {
		return PlaceOrderResult{}, err
	}
	hasStock, hasPhone, hasNote, err := requireShopTables(st.Schema)
	if err != nil {
		return PlaceOrderResult{}, err
	}

	// If payOS is requested, verify credentials exist before mutating stock/orders.
	var payosCfg *PayOSConfig
	if in.PaymentProvider == "payos" {
		cfg, err := s.loadPayOSConfig(ctx, projectID)
		if err != nil {
			return PlaceOrderResult{}, err
		}
		payosCfg = &cfg
	}

	schemaName := SchemaName(projectID)
	// Trusted server action runs under the app's own isolated role with IsBuilder=true so it can
	// lock products, decrement stock, and allow guest checkout while keeping tenant isolation.
	actionSess := Session{UserID: sess.UserID, Roles: sess.Roles, IsBuilder: true}

	var result PlaceOrderResult
	var computedTotal int64

	err = WithApp(ctx, s.Pooled, projectID, actionSess, DefaultVisitorLimits, func(tx *gorm.DB) error {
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
			qualified(schemaName, "products"),
			strings.Join(placeholders, ", "),
		)

		rows, err := tx.Raw(selectSQL, args...).Rows()
		if err != nil {
			return err
		}
		found := make(map[string]lockedProduct, len(productIDs))
		for rows.Next() {
			var p lockedProduct
			if err := rows.Scan(&p.ID, &p.Name, &p.Price, &p.Stock); err != nil {
				rows.Close()
				return err
			}
			found[p.ID] = p
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		var total int64
		for _, pid := range productIDs {
			p, ok := found[pid]
			if !ok {
				return fmt.Errorf("%w: %s", ErrProductNotFound, pid)
			}
			qty := qtyByProduct[pid]
			if hasStock && p.Stock < qty {
				return &StockError{
					ProductID:   p.ID,
					ProductName: p.Name,
					Available:   p.Stock,
					Requested:   qty,
				}
			}
			if p.Price < 0 {
				return fmt.Errorf("%w: product %q has a negative price", ErrInvalidAction, p.Name)
			}
			if p.Price > 0 && qty > math.MaxInt64/p.Price {
				return fmt.Errorf("%w: order total overflows", ErrInvalidAction)
			}
			lineTotal := p.Price * qty
			if total > math.MaxInt64-lineTotal {
				return fmt.Errorf("%w: order total overflows", ErrInvalidAction)
			}
			total += lineTotal
		}
		computedTotal = total

		if hasStock {
			updateStockSQL := fmt.Sprintf(
				`UPDATE %s SET "stock" = "stock" - ?, "updated_at" = now() WHERE "id" = ?`,
				qualified(schemaName, "products"),
			)
			for _, pid := range productIDs {
				if err := tx.Exec(updateStockSQL, qtyByProduct[pid], pid).Error; err != nil {
					return err
				}
			}
		}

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
		orderQ, err := CompileInsert(schemaName, st.Schema, "orders", orderValues, sess.UserID)
		if err != nil {
			return err
		}
		orderRows, err := RunMutation(tx, orderQ)
		if err != nil {
			return err
		}
		if len(orderRows) != 1 {
			return ErrNotPermitted
		}
		orderRow := orderRows[0]
		orderID, _ := orderRow["id"].(string)

		itemRows := make([]Row, 0, len(productIDs))
		for _, pid := range productIDs {
			p := found[pid]
			lineQ, err := CompileInsert(schemaName, st.Schema, "order_items", map[string]any{
				"order_id":     orderID,
				"product_id":   p.ID,
				"product_name": p.Name,
				"unit_price":   p.Price,
				"quantity":     qtyByProduct[pid],
			}, sess.UserID)
			if err != nil {
				return err
			}
			saved, err := RunMutation(tx, lineQ)
			if err != nil {
				return err
			}
			if len(saved) != 1 {
				return ErrNotPermitted
			}
			itemRows = append(itemRows, saved[0])
		}

		result = PlaceOrderResult{Order: orderRow, Items: itemRows}
		return nil
	})
	if err != nil {
		return PlaceOrderResult{}, classify(err)
	}

	if payosCfg != nil && computedTotal > 0 {
		orderID, _ := result.Order["id"].(string)
		orderCode, err := generateOrderCode()
		if err != nil {
			return result, err
		}
		if err := s.recordOrderCode(ctx, projectID, orderCode, orderID, computedTotal, "payos"); err != nil {
			return result, err
		}
		provider := s.newPayOSProvider(*payosCfg)
		desc := fmt.Sprintf("Order %s", shortOrderRef(orderID))
		if len(desc) > maxPayOSDescription {
			desc = desc[:maxPayOSDescription]
		}
		link, err := provider.CreatePaymentLink(ctx, CreatePaymentLinkRequest{
			OrderCode:   orderCode,
			Amount:      computedTotal,
			Description: desc,
			ReturnURL:   in.ReturnURL,
			CancelURL:   in.CancelURL,
		})
		if err != nil {
			return result, err
		}
		result.Payment = &PaymentLinkInfo{
			Provider:    provider.Name(),
			OrderCode:   link.OrderCode,
			CheckoutURL: link.CheckoutURL,
			QRCode:      link.QRCode,
		}
	}

	return result, nil
}

func shortOrderRef(orderID string) string {
	cleaned := strings.ReplaceAll(orderID, "-", "")
	if len(cleaned) > 8 {
		return strings.ToUpper(cleaned[:8])
	}
	return strings.ToUpper(cleaned)
}

func generateOrderCode() (int64, error) {
	// Millisecond timestamp (13 digits) * 100 + 2 random digits -> 15 digits, well within JS MAX_SAFE_INTEGER (16 digits).
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	suffix := int64(binary.BigEndian.Uint16(b[:]) % 100)
	code := time.Now().UnixMilli()*100 + suffix
	if code <= 0 || code > maxPayOSOrderCode {
		code = (code % (maxPayOSOrderCode - 1)) + 1
	}
	return code, nil
}
