package commerce

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/modules/payments"
	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/security"
	"my-go-app/pkg/configs"
)

const testLoginRole = "api_login"

func loadShopSchema(t *testing.T) appdata.Schema {
	t.Helper()
	raw, err := os.ReadFile("../appdata/testdata/shop-template.json")
	if err != nil {
		t.Fatal(err)
	}
	var s appdata.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newTestSealer(t *testing.T) security.Sealer {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	box, err := security.NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func jsonInt64(v any) (int64, error) {
	switch val := v.(type) {
	case json.Number:
		return val.Int64()
	case float64:
		if val != float64(int64(val)) {
			return 0, errors.New("not an integer")
		}
		return int64(val), nil
	case string:
		return strconv.ParseInt(val, 10, 64)
	default:
		return 0, errors.New("not a number")
	}
}

type commerceFixture struct {
	appSvc   *appdata.Service
	paySvc   *payments.Service
	commMod  *Module
	commSvc  *Service
	project  string
	sealer   security.Sealer
	eventBus *events.Bus
}

func newCommerceFixture(t *testing.T) *commerceFixture {
	t.Helper()
	admin := os.Getenv("APPDATA_TEST_DATABASE_URL")
	pooled := os.Getenv("APPDATA_TEST_POOLED_URL")
	if admin == "" || pooled == "" {
		t.Skip("set APPDATA_TEST_DATABASE_URL and APPDATA_TEST_POOLED_URL (see ../appdata/compose.test.yml)")
	}
	ctx := context.Background()
	appSvc, err := appdata.Open(ctx, appdata.ServiceConfig{
		AdminURL:  admin,
		PooledURL: pooled,
		LoginRole: testLoginRole,
	})
	if err != nil {
		t.Fatal(err)
	}

	sealer := newTestSealer(t)
	bus := events.NewBus()
	payMod := payments.New(payments.Deps{
		AdminDB: appSvc.Migrator.DB,
		Sealer:  sealer,
		Bus:     bus,
	})
	paySvc := payMod.Service()
	if err := paySvc.EnsureTables(ctx); err != nil {
		t.Fatal(err)
	}

	commMod := New(Deps{
		AppData:  appSvc,
		Payments: paySvc,
		Bus:      bus,
	})
	t.Cleanup(commMod.Close)

	project := fmt.Sprintf("comm-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		name := appdata.SchemaName(project)
		appSvc.Migrator.DB.Exec(fmt.Sprintf(`DROP SCHEMA IF EXISTS "%s" CASCADE`, name))
		appSvc.Migrator.DB.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS "%s"`, name))
		appSvc.Migrator.DB.Exec(`DELETE FROM appmeta.apps WHERE project_id = ?`, project)
		appSvc.Migrator.DB.Exec(`DELETE FROM appmeta.migrations WHERE project_id = ?`, project)
		appSvc.Migrator.DB.Exec(`DELETE FROM appmeta.payment_configs WHERE project_id = ?`, project)
		appSvc.Migrator.DB.Exec(`DELETE FROM appmeta.order_codes WHERE project_id = ?`, project)
		appSvc.Migrator.DB.Exec(`DELETE FROM appmeta.payment_events WHERE project_id = ?`, project)
	})

	return &commerceFixture{
		appSvc:   appSvc,
		paySvc:   paySvc,
		commMod:  commMod,
		commSvc:  commMod.Service(),
		project:  project,
		sealer:   sealer,
		eventBus: bus,
	}
}

func TestPlaceOrderServerPricingStockAndGuestCheckout(t *testing.T) {
	ctx := context.Background()
	fx := newCommerceFixture(t)
	if _, err := fx.appSvc.Apply(ctx, fx.project, loadShopSchema(t), appdata.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	admin := appdata.Session{UserID: "ada", Roles: []string{"admin"}}
	p1, err := fx.appSvc.Insert(ctx, fx.project, admin, "products", map[string]any{
		"name": "Espresso Beans", "slug": "espresso-beans", "price": 250000, "stock": 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := fx.appSvc.Insert(ctx, fx.project, admin, "products", map[string]any{
		"name": "Ceramic Mug", "slug": "ceramic-mug", "price": 120000, "stock": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	p1ID := p1["id"].(string)
	p2ID := p2["id"].(string)

	// Guest checkout (anonymous session) with duplicate product lines merged server-side.
	res, err := fx.commSvc.PlaceOrder(ctx, fx.project, appdata.Session{}, PlaceOrderInput{
		CustomerName:    "Guest Buyer",
		Email:           "guest@example.com",
		ShippingAddress: "42 Nguyen Hue, HCMC",
		Items: []OrderItemInput{
			{ProductID: p1ID, Quantity: 1},
			{ProductID: p1ID, Quantity: 2}, // merged -> 3 * 250000 = 750000
			{ProductID: p2ID, Quantity: 1}, // 1 * 120000 = 120000
		},
	})
	if err != nil {
		t.Fatalf("guest PlaceOrder failed: %v", err)
	}
	if res.Order["status"] != "pending" {
		t.Fatalf("expected status=pending, got %v", res.Order["status"])
	}
	if got, err := jsonInt64(res.Order["total"]); err != nil || got != 870000 {
		t.Fatalf("expected server-computed total=870000, got %v (err=%v)", res.Order["total"], err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected 2 merged order_items, got %d", len(res.Items))
	}

	// Verify stock decremented atomically: p1 5->2, p2 2->1.
	prods, err := fx.appSvc.Query(ctx, fx.project, appdata.Session{}, appdata.Query{Table: "products", Sort: []appdata.Sort{{Column: "slug"}}})
	if err != nil {
		t.Fatal(err)
	}
	stocks := map[string]int64{}
	for _, row := range prods.Rows {
		v, err := jsonInt64(row["stock"])
		if err != nil {
			t.Fatal(err)
		}
		stocks[row["slug"].(string)] = v
	}
	if stocks["espresso-beans"] != 2 || stocks["ceramic-mug"] != 1 {
		t.Fatalf("unexpected remaining stocks: %+v", stocks)
	}

	// Ordering more than remaining stock must fail and roll back completely.
	_, err = fx.commSvc.PlaceOrder(ctx, fx.project, appdata.Session{UserID: "alice"}, PlaceOrderInput{
		CustomerName:    "Alice",
		Email:           "alice@example.com",
		ShippingAddress: "1 Main St",
		Items: []OrderItemInput{
			{ProductID: p1ID, Quantity: 1}, // has 2
			{ProductID: p2ID, Quantity: 5}, // only 1 left -> must roll back p1 too
		},
	})
	if !errors.Is(err, ErrInsufficientStock) {
		t.Fatalf("expected ErrInsufficientStock, got %v", err)
	}

	// Confirm p1 stock was NOT decremented by the failed transaction.
	prodsAfter, _ := fx.appSvc.Query(ctx, fx.project, appdata.Session{}, appdata.Query{
		Table: "products",
		Where: &appdata.Filter{Column: "slug", Op: appdata.OpEq, Value: "espresso-beans"},
	})
	if v, err := jsonInt64(prodsAfter.Rows[0]["stock"]); err != nil || v != 2 {
		t.Fatalf("p1 stock should still be 2 after rollback, got %v", prodsAfter.Rows[0]["stock"])
	}
}

func TestPlaceOrderConcurrentStockLockPreventsOversell(t *testing.T) {
	ctx := context.Background()
	fx := newCommerceFixture(t)
	if _, err := fx.appSvc.Apply(ctx, fx.project, loadShopSchema(t), appdata.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	admin := appdata.Session{UserID: "ada", Roles: []string{"admin"}}
	p, err := fx.appSvc.Insert(ctx, fx.project, admin, "products", map[string]any{
		"name": "Limited Sneaker", "slug": "limited-sneaker", "price": 1000000, "stock": 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	pid := p["id"].(string)

	var okCount, stockErrCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := fx.commSvc.PlaceOrder(ctx, fx.project, appdata.Session{UserID: "buyer"}, PlaceOrderInput{
				CustomerName:    "Buyer",
				Email:           "buyer@example.com",
				ShippingAddress: "123 St",
				Items:           []OrderItemInput{{ProductID: pid, Quantity: 1}},
			})
			if err == nil {
				okCount.Add(1)
			} else if errors.Is(err, ErrInsufficientStock) {
				stockErrCount.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 3 || stockErrCount.Load() != 3 {
		t.Fatalf("expected 3 successes and 3 insufficient-stock errors, got ok=%d stockErr=%d", okCount.Load(), stockErrCount.Load())
	}
	prods, _ := fx.appSvc.Query(ctx, fx.project, appdata.Session{}, appdata.Query{
		Table: "products",
		Where: &appdata.Filter{Column: "id", Op: appdata.OpEq, Value: pid},
	})
	if v, err := jsonInt64(prods.Rows[0]["stock"]); err != nil || v != 0 {
		t.Fatalf("expected final stock=0, got %v", prods.Rows[0]["stock"])
	}
}

func TestPayOSCheckoutAndIdempotentWebhook(t *testing.T) {
	ctx := context.Background()
	fx := newCommerceFixture(t)
	if _, err := fx.appSvc.Apply(ctx, fx.project, loadShopSchema(t), appdata.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}

	const (
		clientID    = "payos-client-123456"
		apiKey      = "payos-api-secret-xyz"
		checksumKey = "payos-checksum-secret-key"
	)

	// Mock payOS server verifies headers & HMAC-SHA256 request signature.
	var capturedOrderCode int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/payment-requests" || r.Method != http.MethodPost {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("x-client-id") != clientID || r.Header.Get("x-api-key") != apiKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			OrderCode   int64  `json:"orderCode"`
			Amount      int64  `json:"amount"`
			Description string `json:"description"`
			ReturnURL   string `json:"returnUrl"`
			CancelURL   string `json:"cancelUrl"`
			Signature   string `json:"signature"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		expectedSig := payments.SignPayOSRequest(checksumKey, payments.CreatePaymentLinkRequest{
			OrderCode:   req.OrderCode,
			Amount:      req.Amount,
			Description: req.Description,
			ReturnURL:   req.ReturnURL,
			CancelURL:   req.CancelURL,
		})
		if req.Signature != expectedSig {
			http.Error(w, "bad signature", http.StatusBadRequest)
			return
		}
		capturedOrderCode = req.OrderCode
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": "00",
			"desc": "success",
			"data": map[string]any{
				"orderCode":   req.OrderCode,
				"checkoutUrl": "https://pay.payos.vn/web/mock-checkout",
				"qrCode":      "000201010212...",
			},
		})
	}))
	defer srv.Close()
	fx.paySvc.PayOSBaseURL = srv.URL
	fx.paySvc.HTTPClient = srv.Client()

	// Save encrypted payOS config and verify status never leaks secrets.
	status, err := fx.paySvc.SavePayOSConfig(ctx, fx.project, payments.PayOSConfig{
		ClientID:    clientID,
		APIKey:      apiKey,
		ChecksumKey: checksumKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !status.Configured || status.ClientIDHint != "...3456" {
		t.Fatalf("unexpected payOS status: %+v", status)
	}

	admin := appdata.Session{UserID: "ada", Roles: []string{"admin"}}
	p, err := fx.appSvc.Insert(ctx, fx.project, admin, "products", map[string]any{
		"name": "Matcha Tin", "slug": "matcha-tin", "price": 180000, "stock": 10,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Place order with payOS checkout link.
	placed, err := fx.commSvc.PlaceOrder(ctx, fx.project, appdata.Session{UserID: "alice"}, PlaceOrderInput{
		CustomerName:    "Alice",
		Email:           "alice@example.com",
		ShippingAddress: "12 Le Loi",
		Items:           []OrderItemInput{{ProductID: p["id"].(string), Quantity: 2}},
		PaymentProvider: "payos",
		ReturnURL:       "https://shop.example.com/thanks",
		CancelURL:       "https://shop.example.com/cart",
	})
	if err != nil {
		t.Fatalf("PlaceOrder with payOS failed: %v", err)
	}
	if placed.Payment == nil || placed.Payment.CheckoutURL != "https://pay.payos.vn/web/mock-checkout" {
		t.Fatalf("expected payment link, got %+v", placed.Payment)
	}
	if capturedOrderCode == 0 || capturedOrderCode != placed.Payment.OrderCode {
		t.Fatalf("orderCode mismatch: captured=%d result=%d", capturedOrderCode, placed.Payment.OrderCode)
	}

	// Build a valid signed payOS webhook payload (including null/empty fields).
	makeWebhook := func(amount int64, sigKey string) []byte {
		data := map[string]any{
			"orderCode":   capturedOrderCode,
			"amount":      amount,
			"description": "Order payment",
			"code":        "00",
			"desc":        "success",
			"reference":   "FT261211001",
			"virtualAcct": nil,
		}
		sig := payments.SignPayOSWebhookData(sigKey, data)
		raw, _ := json.Marshal(map[string]any{
			"code":      "00",
			"desc":      "success",
			"success":   true,
			"data":      data,
			"signature": sig,
		})
		return raw
	}

	// Tampered signature must be rejected.
	if _, err := fx.paySvc.HandlePayOSWebhook(ctx, fx.project, makeWebhook(360000, "wrong-key")); !errors.Is(err, payments.ErrInvalidWebhook) {
		t.Fatalf("expected ErrInvalidWebhook for wrong signature, got %v", err)
	}

	// Underpaid amount must be rejected.
	if _, err := fx.paySvc.HandlePayOSWebhook(ctx, fx.project, makeWebhook(1000, checksumKey)); !errors.Is(err, payments.ErrInvalidWebhook) {
		t.Fatalf("expected ErrInvalidWebhook for amount mismatch, got %v", err)
	}

	// Valid webhook publishes PaymentSucceeded and commerce settlement marks the order paid.
	whRes, err := fx.paySvc.HandlePayOSWebhook(ctx, fx.project, makeWebhook(360000, checksumKey))
	if err != nil {
		t.Fatalf("valid webhook failed: %v", err)
	}
	if !whRes.Paid || whRes.Duplicate || whRes.OrderID != placed.Order["id"].(string) {
		t.Fatalf("unexpected webhook result: %+v", whRes)
	}

	// Verify order status is now 'paid'.
	orders, err := fx.appSvc.Query(ctx, fx.project, appdata.Session{UserID: "alice"}, appdata.Query{Table: "orders"})
	if err != nil || len(orders.Rows) != 1 || orders.Rows[0]["status"] != "paid" {
		t.Fatalf("expected order status=paid, got %+v err=%v", orders.Rows, err)
	}

	// Duplicate webhook is acknowledged idempotently.
	dupRes, err := fx.paySvc.HandlePayOSWebhook(ctx, fx.project, makeWebhook(360000, checksumKey))
	if err != nil || !dupRes.Duplicate || !dupRes.Paid {
		t.Fatalf("expected idempotent duplicate ack, got %+v err=%v", dupRes, err)
	}

	// Delete config and verify GetPayOSStatus reports unconfigured.
	if err := fx.paySvc.DeletePayOSConfig(ctx, fx.project); err != nil {
		t.Fatal(err)
	}
	after, err := fx.paySvc.GetPayOSStatus(ctx, fx.project)
	if err != nil || after.Configured {
		t.Fatalf("expected Configured=false after delete, got %+v err=%v", after, err)
	}
}

type fakeOrderSvc struct {
	err error
}

func (f *fakeOrderSvc) PlaceOrder(context.Context, string, appdata.Session, PlaceOrderInput) (PlaceOrderResult, error) {
	return PlaceOrderResult{Order: appdata.Row{"id": "ord-1", "status": "pending", "total": 100000}}, f.err
}

func TestCommerceHTTPErrorsAnd503(t *testing.T) {
	appOff := fiber.New(configs.Fiber())
	hOff := NewHandler(nil, nil)
	appOff.Post("/public/projects/:projectId/app-data/actions/place-order", hOff.PlaceOrder)
	res, err := appOff.Test(httptest.NewRequest(fiber.MethodPost, "/public/projects/p1/app-data/actions/place-order", strings.NewReader(`{}`)))
	if err != nil || res.StatusCode != fiber.StatusServiceUnavailable {
		t.Fatalf("expected 503 when nil, got %v err=%v", res, err)
	}

	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"stock":          {&StockError{ProductID: "p1", ProductName: "Shoe", Available: 1, Requested: 3}, fiber.StatusConflict},
		"invalid action": {ErrInvalidAction, fiber.StatusBadRequest},
		"not configured": {payments.ErrPaymentNotConfigured, fiber.StatusBadRequest},
		"no sealer":      {payments.ErrEncryptionUnavailable, fiber.StatusServiceUnavailable},
		"upstream":       {payments.ErrPaymentProvider, fiber.StatusBadGateway},
		"missing prod":   {ErrProductNotFound, fiber.StatusNotFound},
		"internal":       {errors.New("secret-db-err"), fiber.StatusInternalServerError},
	} {
		app := fiber.New(configs.Fiber())
		h := NewHandler(&fakeOrderSvc{err: tc.err}, nil)
		app.Post("/public/projects/:projectId/app-data/actions/place-order", h.PlaceOrder)
		req := httptest.NewRequest(fiber.MethodPost, "/public/projects/p1/app-data/actions/place-order", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		r, err := app.Test(req)
		if err != nil || r.StatusCode != tc.want {
			t.Errorf("%s: got %v, want %d (err=%v)", name, r, tc.want, err)
		}
	}
}
