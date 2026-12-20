package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	userInfoCachePrefix   = "auth:userinfo:"
	defaultUserInfoTTL    = 5 * time.Minute
	maxUserInfoRespBytes  = 256 << 10 // 256 KiB
	maxUserInfoMemEntries = 2048
)

type memUserInfoEntry struct {
	info      UserInfo
	expiresAt time.Time
}

// UserInfoClient fetches OIDC userinfo claims from Zitadel and caches them briefly
// in Redis (when provided) or in a bounded in-memory TTL map keyed by token hash.
type UserInfoClient struct {
	url        string
	rdb        *redis.Client
	httpClient *http.Client
	ttl        time.Duration
	now        func() time.Time

	mu  sync.Mutex
	mem map[string]memUserInfoEntry
}

// NewUserInfoClient constructs a UserInfoClient. rdb may be nil.
func NewUserInfoClient(userInfoURL string, rdb *redis.Client, httpClient *http.Client) *UserInfoClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout, CheckRedirect: rejectRedirect}
	}
	return &UserInfoClient{
		url:        strings.TrimSpace(userInfoURL),
		rdb:        rdb,
		httpClient: httpClient,
		ttl:        defaultUserInfoTTL,
		now:        time.Now,
		mem:        make(map[string]memUserInfoEntry),
	}
}

// Fetch returns OIDC profile claims for accessToken, validating that sub matches expectedSub.
func (c *UserInfoClient) Fetch(ctx context.Context, accessToken, expectedSub string, tokenExp time.Time) (*UserInfo, error) {
	if c == nil || c.url == "" || accessToken == "" {
		return nil, ErrUserInfoUnavailable
	}

	ttl := c.effectiveTTL(tokenExp)
	sum := sha256.Sum256([]byte(accessToken))
	hashHex := hex.EncodeToString(sum[:])

	if cached, ok := c.getCached(ctx, hashHex); ok {
		if expectedSub != "" && cached.Subject != expectedSub {
			return nil, ErrUserInfoUnavailable
		}
		return cached, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", ErrUserInfoUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: request failed", ErrUserInfoUnavailable)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", ErrUserInfoUnavailable, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUserInfoRespBytes+1))
	if err != nil || len(body) > maxUserInfoRespBytes {
		return nil, fmt.Errorf("%w: invalid response size", ErrUserInfoUnavailable)
	}

	var info UserInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("%w: invalid json", ErrUserInfoUnavailable)
	}
	info.Subject = strings.TrimSpace(info.Subject)
	info.Email = strings.TrimSpace(info.Email)
	info.GivenName = strings.TrimSpace(info.GivenName)
	info.FamilyName = strings.TrimSpace(info.FamilyName)
	info.Name = strings.TrimSpace(info.Name)
	info.Picture = strings.TrimSpace(info.Picture)

	if expectedSub != "" && info.Subject != expectedSub {
		return nil, fmt.Errorf("%w: subject mismatch", ErrUserInfoUnavailable)
	}

	c.setCached(ctx, hashHex, &info, ttl)
	return &info, nil
}

func (c *UserInfoClient) effectiveTTL(tokenExp time.Time) time.Duration {
	ttl := c.ttl
	if !tokenExp.IsZero() {
		rem := tokenExp.Sub(c.now())
		if rem <= 0 {
			return 0
		}
		if rem < ttl {
			return rem
		}
	}
	return ttl
}

func (c *UserInfoClient) getCached(ctx context.Context, hashHex string) (*UserInfo, bool) {
	if c.rdb != nil {
		if raw, err := c.rdb.Get(ctx, userInfoCachePrefix+hashHex).Bytes(); err == nil {
			var info UserInfo
			if json.Unmarshal(raw, &info) == nil {
				return &info, true
			}
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.mem[hashHex]
	if !ok {
		return nil, false
	}
	if !c.now().Before(entry.expiresAt) {
		delete(c.mem, hashHex)
		return nil, false
	}
	cp := entry.info
	return &cp, true
}

func (c *UserInfoClient) setCached(ctx context.Context, hashHex string, info *UserInfo, ttl time.Duration) {
	if info == nil || ttl <= 0 {
		return
	}
	if c.rdb != nil {
		if raw, err := json.Marshal(info); err == nil {
			_ = c.rdb.Set(ctx, userInfoCachePrefix+hashHex, raw, ttl).Err()
			return
		}
	}

	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.mem) >= maxUserInfoMemEntries {
		for k, e := range c.mem {
			if !now.Before(e.expiresAt) {
				delete(c.mem, k)
			}
		}
		if len(c.mem) >= maxUserInfoMemEntries {
			for k := range c.mem {
				delete(c.mem, k)
				break
			}
		}
	}
	c.mem[hashHex] = memUserInfoEntry{info: *info, expiresAt: now.Add(ttl)}
}
