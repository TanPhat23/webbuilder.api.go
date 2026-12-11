package figma

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	MaxAssetBytes   = 10 << 20
	downloadTimeout = 15 * time.Second
	maxRedirects    = 5
)

// Downloader fetches one Figma-hosted asset.
type Downloader func(ctx context.Context, rawURL string) ([]byte, error)

// AllowedAssetHost accepts the hosts Figma serves rendered images and fills
// from. URLs come from Figma's API responses, never from the user.
func AllowedAssetHost(host string) bool {
	h := strings.ToLower(host)
	return h == "figma.com" || strings.HasSuffix(h, ".figma.com") || strings.HasSuffix(h, ".amazonaws.com")
}

func NewDownloader(hc *http.Client, maxBytes int64, allow func(host string) bool) Downloader {
	client := *hc
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("figma asset: too many redirects")
		}
		if req.URL.Scheme != "https" || !allow(req.URL.Hostname()) {
			return fmt.Errorf("figma asset: redirect to %q not allowed", req.URL.Hostname())
		}
		return nil
	}
	return func(ctx context.Context, rawURL string) ([]byte, error) {
		u, err := url.Parse(rawURL)
		if err != nil || u.Scheme != "https" || !allow(u.Hostname()) {
			return nil, fmt.Errorf("figma asset: host not allowed: %q", rawURL)
		}
		ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("figma asset: status %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("figma asset: larger than %d bytes", maxBytes)
		}
		return data, nil
	}
}
