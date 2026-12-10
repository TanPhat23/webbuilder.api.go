package figma

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func figmaServer(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, srv.Client())
}

func TestClientSendsTokenAndDecodesNodes(t *testing.T) {
	c := figmaServer(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Figma-Token"); got != "tok" {
			t.Errorf("token header = %q", got)
		}
		if r.URL.Path != "/v1/files/FILEKEY1234/nodes" || r.URL.Query().Get("ids") != "1:2" {
			t.Errorf("url = %s", r.URL)
		}
		fmt.Fprint(w, `{"nodes":{"1:2":{"document":{"id":"1:2","type":"FRAME"}}}}`)
	})
	doc, err := c.Nodes(context.Background(), "tok", "FILEKEY1234", "1:2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), `"FRAME"`) {
		t.Fatalf("doc = %s", doc)
	}
}

func TestClientMapsStatusCodes(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusUnauthorized, ErrTokenInvalid},
		{http.StatusForbidden, ErrForbidden},
		{http.StatusNotFound, ErrNodeNotFound},
		{http.StatusTooManyRequests, ErrRateLimited},
	}
	for _, tc := range cases {
		c := figmaServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) })
		if _, err := c.Nodes(context.Background(), "tok", "FILEKEY1234", "1:2"); !errors.Is(err, tc.want) {
			t.Errorf("status %d: err = %v, want %v", tc.status, err, tc.want)
		}
	}
}

func TestClientNullNodeIsNotFound(t *testing.T) {
	c := figmaServer(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"nodes":{"1:2":null}}`) })
	if _, err := c.Nodes(context.Background(), "tok", "FILEKEY1234", "1:2"); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestClientMeForbiddenMeansInvalidToken(t *testing.T) {
	c := figmaServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	if _, err := c.Me(context.Background(), "tok"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestClientRenderPNGBatchesAndSkipsNulls(t *testing.T) {
	var calls atomic.Int32
	c := figmaServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if q.Get("format") != "png" || q.Get("scale") != "2" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		ids := strings.Split(q.Get("ids"), ",")
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			if id == "1:7" {
				parts = append(parts, fmt.Sprintf("%q:null", id))
				continue
			}
			parts = append(parts, fmt.Sprintf("%q:%q", id, "https://figma.com/r/"+id))
		}
		fmt.Fprintf(w, `{"images":{%s}}`, strings.Join(parts, ","))
	})
	ids := make([]string, 120)
	for i := range ids {
		ids[i] = fmt.Sprintf("1:%d", i)
	}
	got, err := c.RenderPNG(context.Background(), "tok", "FILEKEY1234", ids)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}
	if len(got) != 119 || got["1:7"] != "" || got["1:0"] != "https://figma.com/r/1:0" {
		t.Errorf("got %d urls, 1:7=%q, 1:0=%q", len(got), got["1:7"], got["1:0"])
	}
}

func TestClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, &http.Client{Timeout: 20 * time.Millisecond})
	if _, err := c.Me(context.Background(), "tok"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestClientDoesNotFollowRedirectsWithToken(t *testing.T) {
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		fmt.Fprint(w, `{"id":"x"}`)
	}))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/me", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, srv.Client())
	if _, err := c.Me(context.Background(), "tok"); err == nil {
		t.Fatal("expected an error for a redirect response")
	}
	if otherHits.Load() != 0 {
		t.Fatalf("redirect target was hit %d times; token may have leaked", otherHits.Load())
	}
}

func TestClientRenderPNGReturnsPartialOnBatchFailure(t *testing.T) {
	var calls atomic.Int32
	c := figmaServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ids := strings.Split(r.URL.Query().Get("ids"), ",")
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, fmt.Sprintf("%q:%q", id, "https://figma.com/r/"+id))
		}
		fmt.Fprintf(w, `{"images":{%s}}`, strings.Join(parts, ","))
	})
	ids := make([]string, 120)
	for i := range ids {
		ids[i] = fmt.Sprintf("1:%d", i)
	}
	got, err := c.RenderPNG(context.Background(), "tok", "FILEKEY1234", ids)
	if err == nil {
		t.Fatal("expected the batch error to be returned")
	}
	if len(got) != 70 || calls.Load() != 3 {
		t.Errorf("partial results = %d (calls %d), want 70 from batches 1 and 3", len(got), calls.Load())
	}
}
