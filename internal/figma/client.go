package figma

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultBaseURL  = "https://api.figma.com"
	renderBatchSize = 50
	maxJSONBytes    = 64 << 20
)

// ErrForbidden is Figma's 403. It means either a bad token or no access to the
// file; Service tells the two apart with a /v1/me call.
var ErrForbidden = errors.New("figma: forbidden")

type Me struct {
	ID     string `json:"id"`
	Handle string `json:"handle"`
	Email  string `json:"email"`
}

type Client struct {
	baseURL string
	http    *http.Client
}

func NewClient(baseURL string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	// Never follow redirects: Go would forward X-Figma-Token to the target.
	// A 3xx is surfaced as an unexpected-status error instead.
	cp := *hc
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), http: &cp}
}

func (c *Client) Me(ctx context.Context, token string) (Me, error) {
	var me Me
	err := c.get(ctx, token, "/v1/me", nil, &me)
	if errors.Is(err, ErrForbidden) {
		return Me{}, ErrTokenInvalid
	}
	return me, err
}

func (c *Client) Nodes(ctx context.Context, token, fileKey, nodeID string) (json.RawMessage, error) {
	var body struct {
		Nodes map[string]*struct {
			Document json.RawMessage `json:"document"`
		} `json:"nodes"`
	}
	path := "/v1/files/" + url.PathEscape(fileKey) + "/nodes"
	if err := c.get(ctx, token, path, url.Values{"ids": {nodeID}}, &body); err != nil {
		return nil, err
	}
	n := body.Nodes[nodeID]
	if n == nil || len(n.Document) == 0 || string(n.Document) == "null" {
		return nil, ErrNodeNotFound
	}
	return n.Document, nil
}

func (c *Client) ImageFills(ctx context.Context, token, fileKey string) (map[string]string, error) {
	var body struct {
		Meta struct {
			Images map[string]string `json:"images"`
		} `json:"meta"`
	}
	if err := c.get(ctx, token, "/v1/files/"+url.PathEscape(fileKey)+"/images", nil, &body); err != nil {
		return nil, err
	}
	return body.Meta.Images, nil
}

func (c *Client) RenderPNG(ctx context.Context, token, fileKey string, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	var firstErr error
	for start := 0; start < len(ids); start += renderBatchSize {
		end := min(start+renderBatchSize, len(ids))
		var body struct {
			Images map[string]*string `json:"images"`
		}
		q := url.Values{"ids": {strings.Join(ids[start:end], ",")}, "format": {"png"}, "scale": {"2"}}
		if err := c.get(ctx, token, "/v1/images/"+url.PathEscape(fileKey), q, &body); err != nil {
			if isFatal(err) {
				return out, err
			}
			// Figma often fails a single heavy batch (render timeout, 5xx).
			// Keep going and hand back what the other batches produced.
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for id, u := range body.Images {
			if u != nil && *u != "" {
				out[id] = *u
			}
		}
	}
	return out, firstErr
}

// isFatal reports whether err should abort an import: auth, access,
// rate-limit and timeout failures (and cancellation) apply to every call, so
// carrying on would be pointless. ErrForbidden is included because the
// service resolves it into token-invalid or no-access.
func isFatal(err error) bool {
	return errors.Is(err, ErrForbidden) || errors.Is(err, ErrTokenInvalid) || errors.Is(err, ErrNoAccess) ||
		errors.Is(err, ErrRateLimited) || errors.Is(err, ErrTimeout) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (c *Client) get(ctx context.Context, token, path string, query url.Values, out any) error {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Figma-Token", token)
	resp, err := c.http.Do(req)
	if err != nil {
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			return ErrTimeout
		}
		return fmt.Errorf("figma request %s: %w", path, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrTokenInvalid
	case resp.StatusCode == http.StatusForbidden:
		return ErrForbidden
	case resp.StatusCode == http.StatusNotFound:
		return ErrNodeNotFound
	case resp.StatusCode == http.StatusTooManyRequests:
		return ErrRateLimited
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return fmt.Errorf("figma %s: unexpected status %d", path, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBytes)).Decode(out); err != nil {
		return fmt.Errorf("figma %s: decode: %w", path, err)
	}
	return nil
}
