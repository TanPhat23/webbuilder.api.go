package supabaseint

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultAPIBaseURL = "https://api.supabase.com"
	maxResponseBytes  = 2 << 20 // 2 MiB
)

// TokenResponse is returned by Supabase's /v1/oauth/token endpoint.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

// Organization represents a Supabase organization from /v1/organizations.
type Organization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SupabaseProject represents a project from /v1/projects.
type SupabaseProject struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organization_id"`
	Name           string `json:"name"`
	Region         string `json:"region"`
	Status         string `json:"status"`
}

// APIKey represents an API key entry from /v1/projects/{ref}/api-keys.
type APIKey struct {
	Name   string `json:"name"`
	APIKey string `json:"api_key"`
	Type   string `json:"type,omitempty"`
}

// AuthConfig represents the subset of /v1/projects/{ref}/config/auth we manage.
type AuthConfig struct {
	SiteURL                            string `json:"site_url,omitempty"`
	URIAllowList                       string `json:"uri_allow_list,omitempty"`
	MailerAutoconfirm                  bool   `json:"mailer_autoconfirm"`
	SMTPHost                           string `json:"smtp_host,omitempty"`
	SMTPPort                           string `json:"smtp_port,omitempty"`
	SMTPUser                           string `json:"smtp_user,omitempty"`
	SMTPAdminEmail                     string `json:"smtp_admin_email,omitempty"`
	SMTPSenderName                     string `json:"smtp_sender_name,omitempty"`
	MailerSubjectsConfirmation         string `json:"mailer_subjects_confirmation,omitempty"`
	MailerTemplatesConfirmationContent string `json:"mailer_templates_confirmation_content,omitempty"`
}

// ManagementAPI abstracts calls to Supabase's OAuth & Management API for testability.
type ManagementAPI interface {
	ExchangeCode(ctx context.Context, code, codeVerifier, redirectURI string) (*TokenResponse, error)
	RefreshToken(ctx context.Context, refreshToken string) (*TokenResponse, error)
	ListOrganizations(ctx context.Context, accessToken string) ([]Organization, error)
	ListProjects(ctx context.Context, accessToken string) ([]SupabaseProject, error)
	GetAPIKeys(ctx context.Context, accessToken, projectRef string) ([]APIKey, error)
	GetAuthConfig(ctx context.Context, accessToken, projectRef string) (*AuthConfig, error)
	UpdateAuthConfig(ctx context.Context, accessToken, projectRef string, uriAllowList string) error
	PatchAuthConfig(ctx context.Context, accessToken, projectRef string, patch map[string]any) error
	RunSQL(ctx context.Context, accessToken, projectRef, query string) ([]map[string]any, error)
}

// Client is the HTTP implementation of ManagementAPI.
type Client struct {
	baseURL      string
	clientID     string
	clientSecret string
	httpClient   *http.Client
}

// NewClient constructs a Supabase Management API client.
func NewClient(baseURL, clientID, clientSecret string, httpClient *http.Client) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultAPIBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		baseURL:      base,
		clientID:     clientID,
		clientSecret: clientSecret,
		httpClient:   httpClient,
	}
}

func (c *Client) basicAuthHeader() string {
	raw := c.clientID + ":" + c.clientSecret
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(raw))
}

func (c *Client) postTokenForm(ctx context.Context, form url.Values) (*TokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", c.basicAuthHeader())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusBadRequest {
		return nil, ErrTokenExpired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &CodedError{
			Status: http.StatusBadGateway,
			Code:   ErrUpstream.Code,
			Detail: fmt.Sprintf("token endpoint returned HTTP %d", resp.StatusCode),
		}
	}
	var out TokenResponse
	if err := json.Unmarshal(body, &out); err != nil || strings.TrimSpace(out.AccessToken) == "" {
		return nil, ErrUpstream
	}
	return &out, nil
}

func (c *Client) ExchangeCode(ctx context.Context, code, codeVerifier, redirectURI string) (*TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", codeVerifier)
	return c.postTokenForm(ctx, form)
}

func (c *Client) RefreshToken(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	return c.postTokenForm(ctx, form)
}

func (c *Client) doJSON(ctx context.Context, method, path, accessToken string, reqBody any, out any) error {
	var reader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return ErrTokenExpired
	}
	if resp.StatusCode == http.StatusForbidden {
		log.Printf("[supabaseint] %s %s returned HTTP 403: %s", method, path, strings.TrimSpace(string(body)))
		return ErrForbiddenScope
	}
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
		log.Printf("[supabaseint] %s %s returned HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(body)))
		detail := fmt.Sprintf("Supabase rejected the request (HTTP %d).", resp.StatusCode)
		var supaErr struct {
			Message string `json:"message"`
		}
		if jsonErr := json.Unmarshal(body, &supaErr); jsonErr == nil && strings.TrimSpace(supaErr.Message) != "" {
			detail = strings.TrimSpace(supaErr.Message)
		}
		return &CodedError{
			Status: http.StatusBadRequest,
			Code:   "supabase_rejected",
			Detail: detail,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("[supabaseint] %s %s returned HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(body)))
		return &CodedError{
			Status: http.StatusBadGateway,
			Code:   ErrUpstream.Code,
			Detail: fmt.Sprintf("Supabase API returned HTTP %d", resp.StatusCode),
		}
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return ErrUpstream
		}
	}
	return nil
}

func (c *Client) ListOrganizations(ctx context.Context, accessToken string) ([]Organization, error) {
	var orgs []Organization
	if err := c.doJSON(ctx, http.MethodGet, "/v1/organizations", accessToken, nil, &orgs); err != nil {
		return nil, err
	}
	return orgs, nil
}

func (c *Client) ListProjects(ctx context.Context, accessToken string) ([]SupabaseProject, error) {
	var projects []SupabaseProject
	if err := c.doJSON(ctx, http.MethodGet, "/v1/projects", accessToken, nil, &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

func (c *Client) GetAPIKeys(ctx context.Context, accessToken, projectRef string) ([]APIKey, error) {
	var keys []APIKey
	path := "/v1/projects/" + url.PathEscape(projectRef) + "/api-keys?reveal=true"
	if err := c.doJSON(ctx, http.MethodGet, path, accessToken, nil, &keys); err != nil {
		return nil, err
	}
	return keys, nil
}

func (c *Client) GetAuthConfig(ctx context.Context, accessToken, projectRef string) (*AuthConfig, error) {
	var cfg AuthConfig
	path := "/v1/projects/" + url.PathEscape(projectRef) + "/config/auth"
	if err := c.doJSON(ctx, http.MethodGet, path, accessToken, nil, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Client) UpdateAuthConfig(ctx context.Context, accessToken, projectRef string, uriAllowList string) error {
	return c.PatchAuthConfig(ctx, accessToken, projectRef, map[string]any{
		"uri_allow_list": uriAllowList,
	})
}

func (c *Client) PatchAuthConfig(ctx context.Context, accessToken, projectRef string, patch map[string]any) error {
	path := "/v1/projects/" + url.PathEscape(projectRef) + "/config/auth"
	return c.doJSON(ctx, http.MethodPatch, path, accessToken, patch, nil)
}

func (c *Client) RunSQL(ctx context.Context, accessToken, projectRef, query string) ([]map[string]any, error) {
	path := "/v1/projects/" + url.PathEscape(projectRef) + "/database/query"
	var rows []map[string]any
	if err := c.doJSON(ctx, http.MethodPost, path, accessToken, map[string]string{"query": query}, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}
