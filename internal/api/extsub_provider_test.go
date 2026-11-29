package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

// #10: a rule provider (third-party URL) must not reach loopback hosts,
// even through a DNS name / redirect (checked on the dialed IP).
func TestFetchProviderBlocksLoopback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("a.example\n"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	_, err := fetchProvider(context.Background(), u, "t")
	if err == nil || err.Error() != msgProviderHost {
		t.Fatalf("err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("request reached the loopback server")
	}
}
