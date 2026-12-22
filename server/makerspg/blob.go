package makerspg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/pkg/errors"
)

const maxBlobBytes = 6 << 20

var (
	blobTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)
	blobKeyPattern   = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type blobStore struct {
	endpoint   string
	token      string
	client     *http.Client
	signingKey []byte
}

func newBlobStore(endpoint, token string) (*blobStore, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(endpoint != "https://"+u.Host && endpoint != "https://"+u.Host+"/") {
		return nil, errors.New("MEMOS_BLOB_ENDPOINT must be an HTTPS origin without credentials, path, query or fragment")
	}
	if !blobTokenPattern.MatchString(token) {
		return nil, errors.New("MEMOS_BLOB_TOKEN must contain 32-128 URL-safe alphanumeric, dash or underscore characters")
	}
	return &blobStore{
		endpoint: "https://" + u.Host + "/objects/",
		token:    token,
		client: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func blobDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (b *blobStore) put(ctx context.Context, key string, data []byte) error {
	if len(data) > maxBlobBytes {
		return errors.New("blob exceeds 6 MiB")
	}
	if blobDigest(data) != key {
		return errors.New("blob key does not match content")
	}
	_, err := b.request(ctx, http.MethodPut, key, data)
	return err
}

func (b *blobStore) get(ctx context.Context, key string) ([]byte, error) {
	return b.request(ctx, http.MethodGet, key, nil)
}

func (b *blobStore) remove(ctx context.Context, key string) error {
	_, err := b.request(ctx, http.MethodDelete, key, nil)
	return err
}

func (b *blobStore) request(ctx context.Context, method, key string, data []byte) ([]byte, error) {
	if !blobKeyPattern.MatchString(key) {
		return nil, errors.New("invalid blob key")
	}
	endpoint := b.endpoint
	if b.signingKey != nil {
		origin, ok := ctx.Value(blobOriginKey{}).(blobOrigin)
		if !ok || origin.host == "" {
			return nil, errBlobOrigin
		}
		endpoint = "https://" + origin.host + "/objects/"
		if method == http.MethodPut || !presetHost.MatchString(origin.host) {
			if err := b.verifyOrigin(ctx, endpoint); err != nil {
				return nil, err
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint+key, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if b.signingKey != nil {
		b.sign(req, key)
	} else {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	req.Header.Set("Cache-Control", "no-store")
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, errors.Wrap(err, "contact blob service")
	}
	defer resp.Body.Close()
	if method == http.MethodGet && resp.StatusCode == http.StatusNotFound {
		return nil, fs.ErrNotExist
	}
	if method != http.MethodGet && resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if method != http.MethodGet || resp.StatusCode != http.StatusOK {
		return nil, errors.Errorf("blob service %s: HTTP %d", method, resp.StatusCode)
	}
	content, err := io.ReadAll(io.LimitReader(resp.Body, maxBlobBytes+1))
	if err != nil {
		return nil, errors.Wrap(err, "read blob")
	}
	if len(content) > maxBlobBytes || blobDigest(content) != key {
		return nil, errors.New("invalid blob response size or digest")
	}
	return content, nil
}
