package figma

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func only(host string) func(string) bool { return func(h string) bool { return h == host } }

func TestAllowedAssetHost(t *testing.T) {
	cases := map[string]bool{
		"s3-alpha-sig.figma.com": true,
		"figma.com":              true,
		"figma-alpha-api.s3.us-west-2.amazonaws.com": true,
		"figma.com.evil.test":                        false,
		"evilfigma.com":                              false,
		"127.0.0.1":                                  false,
	}
	for host, want := range cases {
		if got := AllowedAssetHost(host); got != want {
			t.Errorf("AllowedAssetHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestDownloaderFetchesAllowedHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("png-bytes")) }))
	defer srv.Close()
	dl := NewDownloader(srv.Client(), 100, only("127.0.0.1"))
	got, err := dl(context.Background(), srv.URL+"/a.png")
	if err != nil || string(got) != "png-bytes" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestDownloaderRejectsPlainHTTPAndOtherHosts(t *testing.T) {
	dl := NewDownloader(http.DefaultClient, 100, only("127.0.0.1"))
	if _, err := dl(context.Background(), "http://127.0.0.1/a.png"); err == nil {
		t.Error("plain http accepted")
	}
	if _, err := dl(context.Background(), "https://example.com/a.png"); err == nil {
		t.Error("other host accepted")
	}
}

func TestDownloaderRejectsOversizedBodies(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(strings.Repeat("x", 11))) }))
	defer srv.Close()
	_, err := NewDownloader(srv.Client(), 10, only("127.0.0.1"))(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("11-byte body with 10-byte limit: got err %v, want a 'larger than' error", err)
	}
}

func TestDownloaderRejectsNonOKStatus(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) }))
	defer srv.Close()
	_, err := NewDownloader(srv.Client(), 100, only("127.0.0.1"))(context.Background(), srv.URL+"/missing.png")
	if err == nil || !strings.Contains(err.Error(), "status 404") {
		t.Fatalf("404 response: got err %v, want a 'status 404' error", err)
	}
}

// Review Focus 3: a redirect must not escape the allowlist.
func TestDownloaderRejectsRedirectToDisallowedHost(t *testing.T) {
	var targetHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			_, port, _ := net.SplitHostPort(r.Host)
			http.Redirect(w, r, "https://localhost:"+port+"/target", http.StatusFound)
			return
		}
		targetHits.Add(1)
		w.Write([]byte("should not be read"))
	}))
	defer srv.Close()
	_, err := NewDownloader(srv.Client(), 100, only("127.0.0.1"))(context.Background(), srv.URL+"/start")
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("redirect to localhost: got err %v, want an allowlist 'not allowed' error", err)
	}
	if n := targetHits.Load(); n != 0 {
		t.Fatalf("redirect target was requested %d times, want 0", n)
	}
}

func TestDownloaderRejectsRedirectToPlainHTTPOnAllowedHost(t *testing.T) {
	var targetHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "http://"+r.Host+"/target", http.StatusFound)
			return
		}
		targetHits.Add(1)
		w.Write([]byte("should not be read"))
	}))
	defer srv.Close()
	_, err := NewDownloader(srv.Client(), 100, only("127.0.0.1"))(context.Background(), srv.URL+"/start")
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("redirect to plain http: got err %v, want an allowlist 'not allowed' error", err)
	}
	if n := targetHits.Load(); n != 0 {
		t.Fatalf("plain-http redirect target was requested %d times, want 0", n)
	}
}

func TestDownloaderFollowsRedirectToAllowedHost(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "https://"+r.Host+"/target", http.StatusFound)
			return
		}
		w.Write([]byte("target-bytes"))
	}))
	defer srv.Close()
	got, err := NewDownloader(srv.Client(), 100, only("127.0.0.1"))(context.Background(), srv.URL+"/start")
	if err != nil || string(got) != "target-bytes" {
		t.Fatalf("redirect to allowed host: got %q, %v; want target-bytes", got, err)
	}
}
