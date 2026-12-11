package payments

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/security"
)

const (
	maxPayOSOrderCode   = int64(9007199254740991) // JS Number.MAX_SAFE_INTEGER
	maxPayOSDescription = 25
)

// CreateOrderPaymentRequest describes a checkout link request for an existing order.
type CreateOrderPaymentRequest struct {
	ProjectID string
	OrderID   string
	Amount    int64
	Provider  string
	ReturnURL string
	CancelURL string
}

// PaymentLinkInfo summarizes a generated hosted checkout link.
type PaymentLinkInfo struct {
	Provider    string `json:"provider"`
	OrderCode   int64  `json:"orderCode"`
	CheckoutURL string `json:"checkoutUrl"`
	QRCode      string `json:"qrCode,omitempty"`
}

// LinkCreator validates payment configuration and generates checkout links for orders.
type LinkCreator interface {
	EnsureConfigured(ctx context.Context, projectID, provider string) error
	CreateOrderPaymentLink(ctx context.Context, req CreateOrderPaymentRequest) (PaymentLinkInfo, error)
}

// WebhookResult summarizes how a webhook was handled.
type WebhookResult struct {
	OrderID   string `json:"orderId,omitempty"`
	OrderCode int64  `json:"orderCode,omitempty"`
	Duplicate bool   `json:"duplicate,omitempty"`
	Paid      bool   `json:"paid"`
}

// Service manages payment provider credentials, hosted checkout link creation, and
// idempotent webhook verification.
type Service struct {
	Store        *Store
	Sealer       security.Sealer
	Bus          *events.Bus
	HTTPClient   *http.Client
	PayOSBaseURL string // optional override for tests; defaults to PayOSDefaultBaseURL
}

// NewService constructs a payments Service.
func NewService(store *Store, sealer security.Sealer, bus *events.Bus) *Service {
	return &Service{
		Store:  store,
		Sealer: sealer,
		Bus:    bus,
	}
}

// EnsureTables initializes the payment metadata tables in appmeta.
func (s *Service) EnsureTables(ctx context.Context) error {
	return s.Store.EnsureTables(ctx)
}

func (s *Service) newPayOSProvider(cfg PayOSConfig) *PayOSProvider {
	return &PayOSProvider{
		Config:     cfg,
		BaseURL:    s.PayOSBaseURL,
		HTTPClient: s.HTTPClient,
	}
}

func paymentAssociatedData(projectID, provider string) []byte {
	return []byte("appdata-payment:" + projectID + ":" + provider)
}

func hintLast4(value string) string {
	v := strings.TrimSpace(value)
	if len(v) <= 4 {
		return v
	}
	return "..." + v[len(v)-4:]
}

// SavePayOSConfig encrypts and stores a project's payOS credentials in appmeta.payment_configs.
func (s *Service) SavePayOSConfig(ctx context.Context, projectID string, cfg PayOSConfig) (PayOSStatus, error) {
	if s.Sealer == nil {
		return PayOSStatus{}, ErrEncryptionUnavailable
	}
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.ChecksumKey = strings.TrimSpace(cfg.ChecksumKey)
	if cfg.ClientID == "" || cfg.APIKey == "" || cfg.ChecksumKey == "" {
		return PayOSStatus{}, fmt.Errorf("%w: clientId, apiKey, and checksumKey are required", ErrInvalidConfig)
	}
	plain, err := json.Marshal(cfg)
	if err != nil {
		return PayOSStatus{}, err
	}
	sealed, err := s.Sealer.Seal(plain, paymentAssociatedData(projectID, ProviderPayOS))
	if err != nil {
		return PayOSStatus{}, err
	}
	hint := hintLast4(cfg.ClientID)
	if err := s.Store.SaveConfig(ctx, projectID, ProviderPayOS, sealed, hint); err != nil {
		return PayOSStatus{}, err
	}
	return PayOSStatus{Configured: true, ClientIDHint: hint}, nil
}

// GetPayOSStatus reports whether a project has payOS configured, without returning any secret.
func (s *Service) GetPayOSStatus(ctx context.Context, projectID string) (PayOSStatus, error) {
	hint, found, err := s.Store.GetConfigHint(ctx, projectID, ProviderPayOS)
	if err != nil {
		return PayOSStatus{}, err
	}
	if !found {
		return PayOSStatus{Configured: false}, nil
	}
	return PayOSStatus{Configured: true, ClientIDHint: hint}, nil
}

// DeletePayOSConfig removes a project's payOS credentials.
func (s *Service) DeletePayOSConfig(ctx context.Context, projectID string) error {
	return s.Store.DeleteConfig(ctx, projectID, ProviderPayOS)
}

func (s *Service) loadPayOSConfig(ctx context.Context, projectID string) (PayOSConfig, error) {
	if s.Sealer == nil {
		return PayOSConfig{}, ErrEncryptionUnavailable
	}
	sealed, err := s.Store.LoadSealedConfig(ctx, projectID, ProviderPayOS)
	if err != nil {
		return PayOSConfig{}, err
	}
	plain, err := s.Sealer.Open(sealed, paymentAssociatedData(projectID, ProviderPayOS))
	if err != nil {
		return PayOSConfig{}, err
	}
	var cfg PayOSConfig
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return PayOSConfig{}, err
	}
	return cfg, nil
}

// EnsureConfigured verifies that provider credentials exist and can be decrypted for projectID.
func (s *Service) EnsureConfigured(ctx context.Context, projectID, provider string) error {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderPayOS:
		_, err := s.loadPayOSConfig(ctx, projectID)
		return err
	default:
		return fmt.Errorf("%w: unsupported provider %q", ErrInvalidConfig, provider)
	}
}

// CreateOrderPaymentLink allocates a unique orderCode, records it in appmeta.order_codes,
// and calls the provider to mint a hosted checkout link.
func (s *Service) CreateOrderPaymentLink(ctx context.Context, req CreateOrderPaymentRequest) (PaymentLinkInfo, error) {
	providerName := strings.ToLower(strings.TrimSpace(req.Provider))
	if providerName != ProviderPayOS {
		return PaymentLinkInfo{}, fmt.Errorf("%w: unsupported provider %q", ErrInvalidConfig, req.Provider)
	}
	cfg, err := s.loadPayOSConfig(ctx, req.ProjectID)
	if err != nil {
		return PaymentLinkInfo{}, err
	}
	orderCode, err := generateOrderCode()
	if err != nil {
		return PaymentLinkInfo{}, err
	}
	if err := s.Store.RecordOrderCode(ctx, req.ProjectID, orderCode, req.OrderID, req.Amount, ProviderPayOS); err != nil {
		return PaymentLinkInfo{}, err
	}
	provider := s.newPayOSProvider(cfg)
	desc := fmt.Sprintf("Order %s", shortOrderRef(req.OrderID))
	if len(desc) > maxPayOSDescription {
		desc = desc[:maxPayOSDescription]
	}
	link, err := provider.CreatePaymentLink(ctx, CreatePaymentLinkRequest{
		OrderCode:   orderCode,
		Amount:      req.Amount,
		Description: desc,
		ReturnURL:   req.ReturnURL,
		CancelURL:   req.CancelURL,
	})
	if err != nil {
		return PaymentLinkInfo{}, err
	}
	return PaymentLinkInfo{
		Provider:    provider.Name(),
		OrderCode:   link.OrderCode,
		CheckoutURL: link.CheckoutURL,
		QRCode:      link.QRCode,
	}, nil
}

// HandlePayOSWebhook verifies the webhook signature, checks amount and idempotency, and publishes
// events.PaymentSucceeded on the event bus. Duplicate deliveries are acknowledged cleanly.
func (s *Service) HandlePayOSWebhook(ctx context.Context, projectID string, rawPayload []byte) (WebhookResult, error) {
	cfg, err := s.loadPayOSConfig(ctx, projectID)
	if err != nil {
		return WebhookResult{}, err
	}
	event, err := s.newPayOSProvider(cfg).VerifyWebhook(rawPayload)
	if err != nil {
		return WebhookResult{}, err
	}
	if !event.Paid {
		return WebhookResult{OrderCode: event.OrderCode, Paid: false}, nil
	}

	orderID, expectedAmount, found, err := s.Store.LookupOrderCode(ctx, projectID, event.OrderCode)
	if err != nil {
		return WebhookResult{}, err
	}
	if !found {
		return WebhookResult{}, fmt.Errorf("%w: unknown orderCode %d", ErrInvalidWebhook, event.OrderCode)
	}
	if event.Amount != expectedAmount {
		return WebhookResult{}, fmt.Errorf("%w: amount mismatch (got %d, expected %d)", ErrInvalidWebhook, event.Amount, expectedAmount)
	}

	inserted, err := s.Store.RecordPaymentEvent(ctx, projectID, ProviderPayOS, event.EventKey, orderID, event.Amount)
	if err != nil {
		return WebhookResult{}, err
	}
	if !inserted {
		return WebhookResult{OrderID: orderID, OrderCode: event.OrderCode, Duplicate: true, Paid: true}, nil
	}

	if err := s.Bus.Publish(ctx, events.PaymentSucceeded{
		ProjectID: projectID,
		OrderID:   orderID,
		OrderCode: event.OrderCode,
		Amount:    event.Amount,
		Provider:  ProviderPayOS,
	}); err != nil {
		return WebhookResult{}, err
	}
	return WebhookResult{OrderID: orderID, OrderCode: event.OrderCode, Paid: true}, nil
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
