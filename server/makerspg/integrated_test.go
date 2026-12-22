package makerspg

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIntegratedOrigin(t *testing.T) {
	r := httptest.NewRequest("GET", "https://example.invalid/", nil)
	if originFor(r, "").host != "" {
		t.Fatal("untrusted domain")
	}
	for _, instance := range []string{"https://another.example", "http://example.invalid", "https://example.invalid:8080"} {
		if originFor(r, instance).host != "" {
			t.Fatalf("accepted mismatched origin %q", instance)
		}
	}
	if originFor(r, " https://EXAMPLE.invalid:443/ ").host != "example.invalid" {
		t.Fatal("configured HTTPS origin not recognized")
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

func TestDiscoverMakersDomain(t *testing.T) {
	r := httptest.NewRequest("GET", "http://localhost:9000/", nil)
	r.Header.Set("Cookie", "eo_token=example; eo_time=123; memos_session=private")
	r.Header.Set("X-Forwarded-Host", "other.example.com")
	require.Empty(t, originFor(r, "").host)
	r.Header.Set("eo-pages-host", "Notes.Example.com:443")
	for _, instance := range []string{"", "https://canonical.example.org"} {
		origin := originFor(r, instance)
		require.Equal(t, "notes.example.com", origin.host)
		require.Empty(t, origin.cookies)
	}
	r.Header.Add("eo-pages-host", "other.example.com")
	require.Empty(t, originFor(r, "").host)
	for _, invalid := range []string{
		"", "localhost", "127.0.0.1", "[::1]", "example.com:8080", "a.example,b.example",
		"user@notes.example", "notes.example/path", "notes.example?x", "notes.example#x",
		"notes..example", "-notes.example", "notes-.example", strings.Repeat("a", 64) + ".example",
	} {
		r.Header.Set("eo-pages-host", invalid)
		require.Empty(t, originFor(r, "").host, invalid)
	}
}

func TestBlobDialAddresses(t *testing.T) {
	for _, addr := range []string{
		"0.0.0.1", "127.0.0.1", "10.2.3.4", "169.254.169.254", "192.168.1.1", "100.64.0.1",
		"::1", "fe80::1", "fd00::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1",
	} {
		require.False(t, publicBlobIP(netip.MustParseAddr(addr)), addr)
	}
	for _, addr := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		require.True(t, publicBlobIP(netip.MustParseAddr(addr)), addr)
	}
}

func TestDiscoveredDomainMustProveBinding(t *testing.T) {
	r := httptest.NewRequest("GET", "http://localhost:9000/", nil)
	r.Header.Set("eo-pages-host", "unbound.example.org")
	r.Header.Set("Cookie", "eo_token=example; memos_session=private")
	ctx := context.WithValue(t.Context(), blobOriginKey{}, originFor(r, ""))
	b := integratedStore("sk_fixture")
	data := []byte("private attachment")
	key := blobDigest(data)
	probes := 0
	b.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		probes++
		require.Equal(t, "POST", req.Method)
		require.NotContains(t, req.URL.Path, key)
		require.Empty(t, req.Header.Get("Cookie"))
		require.Empty(t, req.Header.Get("Authorization"))
		require.Nil(t, req.Body)
		w := httptest.NewRecorder()
		w.WriteString(strings.Repeat("0", 64))
		return w.Result(), nil
	})
	require.ErrorContains(t, b.put(ctx, key, data), "verification failed")
	_, err := b.get(ctx, key)
	require.ErrorContains(t, err, "verification failed")
	require.Equal(t, 2, probes)
}

// Explicit opt-in only: write one small, content-addressed object and read it back.
func TestLiveIntegratedBlob(t *testing.T) {
	raw := os.Getenv("EO_BLOB_TEST_URL")
	if raw == "" {
		t.Skip("requires signed site URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !siteHost.MatchString(u.Host) {
		t.Fatal("invalid test origin")
	}
	secret := os.Getenv("MY_PG_SECRET_KEY")
	if secret == "" {
		t.Fatal("missing binding")
	}
	r := httptest.NewRequest("GET", raw, nil)
	r.Header.Set("eo-pages-host", u.Host)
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
