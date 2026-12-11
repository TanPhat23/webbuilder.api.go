package appdata

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"my-go-app/internal/figma"
)

func loadShopSchema(t *testing.T) Schema {
	t.Helper()
	raw, err := os.ReadFile("testdata/shop-template.json")
	if err != nil {
		t.Fatal(err)
	}
	var s Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newTestSealer(t *testing.T) Sealer {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	box, err := figma.NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestPlaceOrderServerPricingStockAndGuestCheckout(t *testing.T) {
	ctx := context.Background()
	svc, project := newService(t)
	if _, err := svc.Apply(ctx, project, loadShopSchema(t), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	admin := Session{UserID: "ada", Roles: []string{"admin"}}
	p1, err := svc.Insert(ctx, project, admin, "products", map[string]any{
		"name": "Espresso Beans", "slug": "espresso-beans", "price": 250000, "stock": 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := svc.Insert(ctx, project, admin, "products", map[string]any{
		"name": "Ceramic Mug", "slug": "ceramic-mug", "price": 120000, "stock": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	p1ID := p1["id"].(string)
	p2ID := p2["id"].(string)

	// Guest checkout (anonymous session) with duplicate product lines merged server-side.
	res, err := svc.PlaceOrder(ctx, project, Session{}, PlaceOrderInput{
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
	prods, err := svc.Query(ctx, project, Session{}, Query{Table: "products", Sort: []Sort{{Column: "slug"}}})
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
	_, err = svc.PlaceOrder(ctx, project, Session{UserID: "alice"}, PlaceOrderInput{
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
	prodsAfter, _ := svc.Query(ctx, project, Session{}, Query{Table: "products", Where: &Filter{Column: "slug", Op: OpEq, Value: "espresso-beans"}})
	if v, err := jsonInt64(prodsAfter.Rows[0]["stock"]); err != nil || v != 2 {
		t.Fatalf("p1 stock should still be 2 after rollback, got %v", prodsAfter.Rows[0]["stock"])
	}
}

func TestPlaceOrderConcurrentStockLockPreventsOversell(t *testing.T) {
	ctx := context.Background()
	svc, project := newService(t)
	if _, err := svc.Apply(ctx, project, loadShopSchema(t), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	admin := Session{UserID: "ada", Roles: []string{"admin"}}
	p, err := svc.Insert(ctx, project, admin, "products", map[string]any{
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
			_, err := svc.PlaceOrder(ctx, project, Session{UserID: "buyer"}, PlaceOrderInput{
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
	prods, _ := svc.Query(ctx, project, Session{}, Query{Table: "products", Where: &Filter{Column: "id", Op: OpEq, Value: pid}})
	if v, err := jsonInt64(prods.Rows[0]["stock"]); err != nil || v != 0 {
		t.Fatalf("expected final stock=0, got %v", prods.Rows[0]["stock"])
	}
}

func TestPayOSCheckoutAndIdempotentWebhook(t *testing.T) {
	ctx := context.Background()
	svc, project := newService(t)
	svc.Sealer = newTestSealer(t)
	if _, err := svc.Apply(ctx, project, loadShopSchema(t), ApplyOptions{}); err != nil {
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
		expectedSig := SignPayOSRequest(checksumKey, CreatePaymentLinkRequest{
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
	svc.PayOSBaseURL = srv.URL
	svc.HTTPClient = srv.Client()

	// Save encrypted payOS config and verify status never leaks secrets.
	status, err := svc.SavePayOSConfig(ctx, project, PayOSConfig{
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

	admin := Session{UserID: "ada", Roles: []string{"admin"}}
	p, err := svc.Insert(ctx, project, admin, "products", map[string]any{
		"name": "Matcha Tin", "slug": "matcha-tin", "price": 180000, "stock": 10,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Place order with payOS checkout link.
	placed, err := svc.PlaceOrder(ctx, project, Session{UserID: "alice"}, PlaceOrderInput{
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
		sig := SignPayOSWebhookData(sigKey, data)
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
	if _, err := svc.HandlePayOSWebhook(ctx, project, makeWebhook(360000, "wrong-key")); !errors.Is(err, ErrInvalidWebhook) {
		t.Fatalf("expected ErrInvalidWebhook for wrong signature, got %v", err)
	}

	// Underpaid amount must be rejected.
	if _, err := svc.HandlePayOSWebhook(ctx, project, makeWebhook(1000, checksumKey)); !errors.Is(err, ErrInvalidWebhook) {
		t.Fatalf("expected ErrInvalidWebhook for amount mismatch, got %v", err)
	}

	// Valid webhook marks the order paid.
	whRes, err := svc.HandlePayOSWebhook(ctx, project, makeWebhook(360000, checksumKey))
	if err != nil {
		t.Fatalf("valid webhook failed: %v", err)
	}
	if !whRes.Paid || whRes.Duplicate || whRes.OrderID != placed.Order["id"].(string) {
		t.Fatalf("unexpected webhook result: %+v", whRes)
	}

	// Verify order status is now 'paid'.
	orders, err := svc.Query(ctx, project, Session{UserID: "alice"}, Query{Table: "orders"})
	if err != nil || len(orders.Rows) != 1 || orders.Rows[0]["status"] != "paid" {
		t.Fatalf("expected order status=paid, got %+v err=%v", orders.Rows, err)
	}

	// Duplicate webhook is acknowledged idempotently.
	dupRes, err := svc.HandlePayOSWebhook(ctx, project, makeWebhook(360000, checksumKey))
	if err != nil || !dupRes.Duplicate || !dupRes.Paid {
		t.Fatalf("expected idempotent duplicate ack, got %+v err=%v", dupRes, err)
	}

	// Delete config and verify GetPayOSStatus reports unconfigured.
	if err := svc.DeletePayOSConfig(ctx, project); err != nil {
		t.Fatal(err)
	}
	after, err := svc.GetPayOSStatus(ctx, project)
	if err != nil || after.Configured {
		t.Fatalf("expected Configured=false after delete, got %+v err=%v", after, err)
	}
}
