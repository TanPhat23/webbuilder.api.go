package figma

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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
	if _, err := NewDownloader(srv.Client(), 10, only("127.0.0.1"))(context.Background(), srv.URL); err == nil {
		t.Fatal("11-byte body accepted with a 10-byte limit")
	}
}

// Review Focus 3: a redirect must not escape the allowlist.
func TestDownloaderRejectsRedirectToDisallowedHost(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			_, port, _ := net.SplitHostPort(r.Host)
			http.Redirect(w, r, "https://localhost:"+port+"/target", http.StatusFound)
			return
		}
		w.Write([]byte("should not be read"))
	}))
	defer srv.Close()
	if _, err := NewDownloader(srv.Client(), 100, only("127.0.0.1"))(context.Background(), srv.URL+"/start"); err == nil {
		t.Fatal("redirect to localhost was followed")
	}
}
