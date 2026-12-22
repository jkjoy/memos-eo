package makerspg

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const blobTestToken = "local_test_0123456789abcdefghijklmno"

func TestBlobConfig(t *testing.T) {
	for _, endpoint := range []string{"", "http://host", "https://", "https://user@host", "https://host/path", "https://host/?", "https://host#x"} {
		if _, err := newBlobStore(endpoint, blobTestToken); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
	for _, token := range []string{"", "weak", blobTestToken + "\r\n", strings.Repeat("x", 129)} {
		if _, err := newBlobStore("https://example.test", token); err == nil {
			t.Error("accepted invalid token")
		}
	}
}

func testBlobStore(t *testing.T, handler http.HandlerFunc) *blobStore {
	t.Helper()
	ts := httptest.NewTLSServer(handler)
	t.Cleanup(ts.Close)
	b, err := newBlobStore(ts.URL+"/", blobTestToken)
	if err != nil {
		t.Fatal(err)
	}
	b.client.Transport = ts.Client().Transport
	return b
}

func TestBlobRequests(t *testing.T) {
	data := []byte{0, 127, 128, 254, 255}
	key := blobDigest(data)
	var calls atomic.Int32
	b := testBlobStore(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+blobTestToken || r.URL.Path != "/objects/"+key {
			t.Error("invalid authorization or path")
		}
		switch r.Method {
		case "GET":
			_, _ = w.Write(data)
			return
		case "PUT":
			got, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(got, data) || r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Error("invalid upload")
			}
		case "DELETE":
		default:
			t.Error("unexpected method")
		}
		w.WriteHeader(204)
	})
	ctx := t.Context()
	if err := b.put(ctx, key, data); err != nil {
		t.Fatal(err)
	}
	if got, err := b.get(ctx, key); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("get: %x, %v", got, err)
	}
	if err := b.remove(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := b.get(ctx, "../"); err == nil {
		t.Fatal("accepted path traversal")
	}
	if b.remove(ctx, strings.ToUpper(key)) == nil || b.put(ctx, key, nil) == nil || b.put(ctx, key, make([]byte, maxBlobBytes+1)) == nil || calls.Load() != 3 {
		t.Fatal("invalid request not rejected locally")
	}
}

func TestBlobRejectsRedirectsAndInvalidResponses(t *testing.T) {
	key := blobDigest(nil)
	for _, status := range []int{200, 307, 401, 404, 500} {
		b := testBlobStore(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/other" {
				t.Error("followed redirect")
				return
			}
			w.Header().Set("Location", "/other")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(blobTestToken))
		})
		got, err := b.get(t.Context(), key)
		if err == nil || got != nil || strings.Contains(err.Error(), blobTestToken) || errors.Is(err, fs.ErrNotExist) != (status == 404) {
			t.Errorf("bad error handling for %d", status)
		}
	}
}
