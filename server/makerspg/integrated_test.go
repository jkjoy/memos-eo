package makerspg

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
)

func TestIntegratedOrigin(t *testing.T) {
	r := httptest.NewRequest("GET", "https://example.invalid/", nil)
	if originFor(r, "").host != "" {
		t.Fatal("untrusted domain")
	}
	r.Header.Set("eo-pages-host", "sample.edgeone.run")
	r.Header.Set("Cookie", "eo_token=example; eo_time=123; memos_session=private")
	origin := originFor(r, "")
	if len(origin.cookies) != 2 || origin.host != "sample.edgeone.run" {
		t.Fatal("unexpected gateway cookies")
	}
	ctx := context.WithValue(t.Context(), blobOriginKey{}, origin)
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://sample.edgeone.run/objects/abc", nil)
	integratedStore("sk_fixture").sign(req, "abc")
	if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "eo_token=example; eo_time=123" || req.Header.Get("X-Memos-Signature") == "" {
		t.Fatal("unexpected headers")
	}
}

// Explicit opt-in only: write one small, content-addressed object and read it back.
func TestLiveIntegratedBlob(t *testing.T) {
	raw := os.Getenv("EO_BLOB_TEST_URL")
	if raw == "" {
		t.Skip("requires signed site URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !presetHost.MatchString(u.Host) {
		t.Fatal("invalid test origin")
	}
	secret := os.Getenv("MY_PG_SECRET_KEY")
	if secret == "" {
		t.Fatal("missing binding")
	}
	r := httptest.NewRequest("GET", raw, nil)
	for _, name := range []string{"eo_token", "eo_time"} {
		r.AddCookie(&http.Cookie{Name: name, Value: u.Query().Get(name)})
	}
	ctx := context.WithValue(t.Context(), blobOriginKey{}, originFor(r, ""))
	b := integratedStore(secret)
	data := []byte("memos-eo blob healthcheck v1")
	key := blobDigest(data)
	if err = b.put(ctx, key, data); err != nil {
		t.Fatal(err)
	}
	got, err := b.get(ctx, key)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatalf("download failed: %v", err)
	}
}
