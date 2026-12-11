package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	PayOSDefaultBaseURL = "https://api-merchant.payos.vn"
	ProviderPayOS       = "payos"
)

var (
	// ErrInvalidConfig means payment provider configuration input is invalid.
	ErrInvalidConfig = errors.New("payments: invalid payment configuration")
	// ErrPaymentNotConfigured means the project has not configured credentials for the payment provider.
	ErrPaymentNotConfigured = errors.New("payments: payment provider is not configured")
	// ErrEncryptionUnavailable means the server has no encryption key configured to seal secrets.
	ErrEncryptionUnavailable = errors.New("payments: secret encryption is not configured on this server")
	// ErrInvalidWebhook means a payment webhook failed signature or payload verification.
	ErrInvalidWebhook = errors.New("payments: invalid payment webhook")
	// ErrPaymentProvider means the upstream payment provider returned an error.
	ErrPaymentProvider = errors.New("payments: payment provider request failed")
)

// CreatePaymentLinkRequest is the provider-agnostic input for creating a hosted checkout link.
type CreatePaymentLinkRequest struct {
	OrderCode   int64
	Amount      int64
	Description string
	ReturnURL   string
	CancelURL   string
}

// PaymentLinkResult is the provider-agnostic response from creating a hosted checkout link.
type PaymentLinkResult struct {
	OrderCode   int64
	CheckoutURL string
	QRCode      string
}

// WebhookEvent is a verified payment settlement event from a provider.
type WebhookEvent struct {
	Provider  string
	EventKey  string
	OrderCode int64
	Amount    int64
	Paid      bool
}

// PaymentProvider abstracts hosted payment providers (starting with payOS).
type PaymentProvider interface {
	Name() string
	CreatePaymentLink(ctx context.Context, req CreatePaymentLinkRequest) (PaymentLinkResult, error)
	VerifyWebhook(payload []byte) (WebhookEvent, error)
}

// PayOSConfig holds one shop owner's payOS channel credentials.
type PayOSConfig struct {
	ClientID    string `json:"clientId"`
	APIKey      string `json:"apiKey"`
	ChecksumKey string `json:"checksumKey"`
}

// PayOSStatus is the safe, secret-free view returned to the editor.
type PayOSStatus struct {
	Configured   bool   `json:"configured"`
	ClientIDHint string `json:"clientIdHint,omitempty"`
}

// PayOSProvider implements PaymentProvider against payOS v2 merchant APIs.
type PayOSProvider struct {
	Config     PayOSConfig
	BaseURL    string
	HTTPClient *http.Client
}

func (p *PayOSProvider) Name() string { return ProviderPayOS }

func (p *PayOSProvider) baseURL() string {
	if strings.TrimSpace(p.BaseURL) != "" {
		return strings.TrimRight(p.BaseURL, "/")
	}
	return PayOSDefaultBaseURL
}

func (p *PayOSProvider) httpClient() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// SignPayOSRequest computes the HMAC-SHA256 hex signature required by payOS /v2/payment-requests:
// amount=..&cancelUrl=..&description=..&orderCode=..&returnUrl=..
func SignPayOSRequest(checksumKey string, req CreatePaymentLinkRequest) string {
	payload := fmt.Sprintf("amount=%d&cancelUrl=%s&description=%s&orderCode=%d&returnUrl=%s",
		req.Amount, req.CancelURL, req.Description, req.OrderCode, req.ReturnURL)
	mac := hmac.New(sha256.New, []byte(checksumKey))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignPayOSWebhookData computes the HMAC-SHA256 hex signature over a payOS webhook `data` object:
// keys sorted alphabetically, joined as key=value with &, null/undefined rendered as empty string.
func SignPayOSWebhookData(checksumKey string, data map[string]any) string {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+formatPayOSWebhookValue(data[k]))
	}
	mac := hmac.New(sha256.New, []byte(checksumKey))
	mac.Write([]byte(strings.Join(parts, "&")))
	return hex.EncodeToString(mac.Sum(nil))
}

func formatPayOSWebhookValue(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		if val == "null" || val == "undefined" {
			return ""
		}
		return val
	case json.Number:
		return val.String()
	case float64:
		if val == float64(int64(val)) {
			return strconv.FormatInt(int64(val), 10)
		}
		return strconv.FormatFloat(val, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(val)
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func (p *PayOSProvider) CreatePaymentLink(ctx context.Context, req CreatePaymentLinkRequest) (PaymentLinkResult, error) {
	body := map[string]any{
		"orderCode":   req.OrderCode,
		"amount":      req.Amount,
		"description": req.Description,
		"returnUrl":   req.ReturnURL,
		"cancelUrl":   req.CancelURL,
		"signature":   SignPayOSRequest(p.Config.ChecksumKey, req),
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return PaymentLinkResult{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL()+"/v2/payment-requests", bytes.NewReader(raw))
	if err != nil {
		return PaymentLinkResult{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-client-id", p.Config.ClientID)
	httpReq.Header.Set("x-api-key", p.Config.APIKey)

	resp, err := p.httpClient().Do(httpReq)
	if err != nil {
		return PaymentLinkResult{}, fmt.Errorf("%w: %v", ErrPaymentProvider, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return PaymentLinkResult{}, fmt.Errorf("%w: could not read response", ErrPaymentProvider)
	}
	var parsed struct {
		Code string `json:"code"`
		Desc string `json:"desc"`
		Data *struct {
			OrderCode   int64  `json:"orderCode"`
			CheckoutURL string `json:"checkoutUrl"`
			QRCode      string `json:"qrCode"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return PaymentLinkResult{}, fmt.Errorf("%w: unexpected response (HTTP %d)", ErrPaymentProvider, resp.StatusCode)
	}
	if resp.StatusCode >= 300 || parsed.Code != "00" || parsed.Data == nil || parsed.Data.CheckoutURL == "" {
		return PaymentLinkResult{}, fmt.Errorf("%w: payOS code=%s desc=%s", ErrPaymentProvider, parsed.Code, parsed.Desc)
	}
	return PaymentLinkResult{
		OrderCode:   parsed.Data.OrderCode,
		CheckoutURL: parsed.Data.CheckoutURL,
		QRCode:      parsed.Data.QRCode,
	}, nil
}

func (p *PayOSProvider) VerifyWebhook(payload []byte) (WebhookEvent, error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var envelope struct {
		Code      string         `json:"code"`
		Desc      string         `json:"desc"`
		Success   bool           `json:"success"`
		Data      map[string]any `json:"data"`
		Signature string         `json:"signature"`
	}
	if err := dec.Decode(&envelope); err != nil {
		return WebhookEvent{}, fmt.Errorf("%w: malformed JSON", ErrInvalidWebhook)
	}
	if len(envelope.Data) == 0 || strings.TrimSpace(envelope.Signature) == "" {
		return WebhookEvent{}, fmt.Errorf("%w: missing data or signature", ErrInvalidWebhook)
	}
	expected := SignPayOSWebhookData(p.Config.ChecksumKey, envelope.Data)
	if !hmac.Equal([]byte(strings.ToLower(strings.TrimSpace(envelope.Signature))), []byte(strings.ToLower(expected))) {
		return WebhookEvent{}, fmt.Errorf("%w: signature mismatch", ErrInvalidWebhook)
	}
	orderCode, err := jsonInt64(envelope.Data["orderCode"])
	if err != nil || orderCode <= 0 {
		return WebhookEvent{}, fmt.Errorf("%w: missing or invalid orderCode", ErrInvalidWebhook)
	}
	amount, err := jsonInt64(envelope.Data["amount"])
	if err != nil || amount < 0 {
		return WebhookEvent{}, fmt.Errorf("%w: missing or invalid amount", ErrInvalidWebhook)
	}
	dataCode, _ := envelope.Data["code"].(string)
	paid := (envelope.Code == "00" || envelope.Success) && (dataCode == "" || dataCode == "00")
	return WebhookEvent{
		Provider:  ProviderPayOS,
		EventKey:  fmt.Sprintf("order:%d", orderCode),
		OrderCode: orderCode,
		Amount:    amount,
		Paid:      paid,
	}, nil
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
