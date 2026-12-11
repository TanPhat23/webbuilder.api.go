package payments

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/security"
	"my-go-app/pkg/configs"
)

func openAdminTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("APPDATA_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set APPDATA_TEST_DATABASE_URL to run payments integration tests")
	}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{
		Logger:         logger.Discard,
		NamingStrategy: schema.NamingStrategy{NoLowerCase: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func newTestSealer(t *testing.T) security.Sealer {
	t.Helper()
	box, err := security.NewSecretBox(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestPayOSWebhookPublishesEventAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	adminDB := openAdminTestDB(t)
	bus := events.NewBus()
	svc := NewService(NewStore(adminDB), newTestSealer(t), bus)
	if err := svc.EnsureTables(ctx); err != nil {
		t.Fatal(err)
	}

	project := fmt.Sprintf("pay-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		adminDB.Exec(`DELETE FROM appmeta.payment_configs WHERE project_id = ?`, project)
		adminDB.Exec(`DELETE FROM appmeta.order_codes WHERE project_id = ?`, project)
		adminDB.Exec(`DELETE FROM appmeta.payment_events WHERE project_id = ?`, project)
	})

	const (
		clientID    = "payos-client-123456"
		apiKey      = "payos-api-secret-xyz"
		checksumKey = "payos-checksum-secret-key"
	)

	status, err := svc.SavePayOSConfig(ctx, project, PayOSConfig{
		ClientID: clientID, APIKey: apiKey, ChecksumKey: checksumKey,
	})
	if err != nil || !status.Configured || status.ClientIDHint != "...3456" {
		t.Fatalf("SavePayOSConfig = %+v, %v", status, err)
	}

	var capturedCode int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			OrderCode int64 `json:"orderCode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		capturedCode = body.OrderCode
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": "00",
			"desc": "success",
			"data": map[string]any{
				"orderCode":   body.OrderCode,
				"checkoutUrl": "https://pay.payos.vn/web/mock",
			},
		})
	}))
	defer srv.Close()
	svc.PayOSBaseURL = srv.URL
	svc.HTTPClient = srv.Client()

	link, err := svc.CreateOrderPaymentLink(ctx, CreateOrderPaymentRequest{
		ProjectID: project,
		OrderID:   "ord-uuid-1234",
		Amount:    250000,
		Provider:  ProviderPayOS,
		ReturnURL: "https://shop.example.com/ok",
		CancelURL: "https://shop.example.com/cancel",
	})
	if err != nil || link.OrderCode != capturedCode {
		t.Fatalf("CreateOrderPaymentLink = %+v, %v", link, err)
	}

	var delivered []events.PaymentSucceeded
	events.Subscribe(bus, func(_ context.Context, ev events.PaymentSucceeded) error {
		delivered = append(delivered, ev)
		return nil
	})

	data := map[string]any{
		"orderCode":   capturedCode,
		"amount":      int64(250000),
		"description": "Order test",
		"code":        "00",
	}
	payload, _ := json.Marshal(map[string]any{
		"code":      "00",
		"desc":      "success",
		"success":   true,
		"data":      data,
		"signature": SignPayOSWebhookData(checksumKey, data),
	})

	res1, err := svc.HandlePayOSWebhook(ctx, project, payload)
	if err != nil || !res1.Paid || res1.Duplicate || res1.OrderID != "ord-uuid-1234" {
		t.Fatalf("first webhook = %+v, %v", res1, err)
	}
	if len(delivered) != 1 || delivered[0].OrderID != "ord-uuid-1234" || delivered[0].Amount != 250000 {
		t.Fatalf("expected 1 PaymentSucceeded event, got %+v", delivered)
	}

	// Duplicate webhook does NOT emit a second event.
	res2, err := svc.HandlePayOSWebhook(ctx, project, payload)
	if err != nil || !res2.Duplicate || !res2.Paid {
		t.Fatalf("duplicate webhook = %+v, %v", res2, err)
	}
	if len(delivered) != 1 {
		t.Fatalf("expected 1 event after duplicate webhook, got %d", len(delivered))
	}
}

type fakePaymentHTTPService struct {
	err error
}

func (f *fakePaymentHTTPService) GetPayOSStatus(context.Context, string) (PayOSStatus, error) {
	return PayOSStatus{Configured: true, ClientIDHint: "...1234"}, f.err
}
func (f *fakePaymentHTTPService) SavePayOSConfig(context.Context, string, PayOSConfig) (PayOSStatus, error) {
	return PayOSStatus{Configured: true, ClientIDHint: "...1234"}, f.err
}
func (f *fakePaymentHTTPService) DeletePayOSConfig(context.Context, string) error {
	return f.err
}
func (f *fakePaymentHTTPService) HandlePayOSWebhook(context.Context, string, []byte) (WebhookResult, error) {
	return WebhookResult{OrderID: "ord-1", OrderCode: 123, Paid: true}, f.err
}

func TestPaymentHTTPErrorsAnd503(t *testing.T) {
	appOff := fiber.New(configs.Fiber())
	hOff := NewHandler(nil)
	appOff.Post("/public/projects/:projectId/app-data/webhooks/payos", hOff.PayOSWebhook)
	res, err := appOff.Test(httptest.NewRequest(fiber.MethodPost, "/public/projects/p1/app-data/webhooks/payos", strings.NewReader(`{}`)))
	if err != nil || res.StatusCode != fiber.StatusServiceUnavailable {
		t.Fatalf("expected 503 when nil, got %v err=%v", res, err)
	}

	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"invalid webhook": {ErrInvalidWebhook, fiber.StatusBadRequest},
		"not configured":  {ErrPaymentNotConfigured, fiber.StatusBadRequest},
		"no sealer":       {ErrEncryptionUnavailable, fiber.StatusServiceUnavailable},
		"upstream":        {ErrPaymentProvider, fiber.StatusBadGateway},
		"internal":        {errors.New("secret-db-err"), fiber.StatusInternalServerError},
	} {
		app := fiber.New(configs.Fiber())
		h := NewHandler(&fakePaymentHTTPService{err: tc.err})
		app.Post("/public/projects/:projectId/app-data/webhooks/payos", h.PayOSWebhook)
		r, err := app.Test(httptest.NewRequest(fiber.MethodPost, "/public/projects/p1/app-data/webhooks/payos", strings.NewReader(`{}`)))
		if err != nil || r.StatusCode != tc.want {
			t.Errorf("%s: got %v, want %d (err=%v)", name, r, tc.want, err)
		}
	}
}
