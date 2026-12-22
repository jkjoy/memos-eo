package makerspg

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type blobOriginKey struct{}
type blobOrigin struct {
	host    string
	cookies []*http.Cookie
}

var presetHost = regexp.MustCompile(`^[a-z0-9-]+\.edgeone\.(run|cool|site)$`)

func originFor(r *http.Request, instance string) blobOrigin {
	host := strings.ToLower(r.Header.Get("eo-pages-host"))
	if host == "" {
		host = strings.ToLower(r.Host)
	}
	if !presetHost.MatchString(host) {
		u, err := url.Parse(instance)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !strings.EqualFold(u.Hostname(), host) {
			return blobOrigin{}
		}
	}
	origin := blobOrigin{host: host}
	if presetHost.MatchString(host) {
		for _, name := range []string{"eo_token", "eo_time"} {
			if cookie, err := r.Cookie(name); err == nil {
				origin.cookies = append(origin.cookies, cookie)
			}
		}
	}
	return origin
}

func mac(key []byte, message string) []byte {
	sum := hmac.New(sha256.New, key)
	sum.Write([]byte(message))
	return sum.Sum(nil)
}

func integratedStore(secret string) *blobStore {
	return &blobStore{signingKey: mac([]byte(secret), "memos-eo/blob/v1"), client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// checkBlob is an opt-in deployment check. Only a time-limited service signature
// can trigger the fixed round trip; no user records or credentials are returned.
func (b *blobStore) checkBlob(w http.ResponseWriter, r *http.Request, origin blobOrigin) {
	w.Header().Set("Cache-Control", "no-store")
	ts := r.Header.Get("X-Memos-Time")
	stamp, err := strconv.ParseInt(ts, 10, 64)
	provided := r.Header.Get("X-Memos-Blob-Check")
	expected := hex.EncodeToString(mac(b.signingKey, "health\n"+origin.host+"\n"+ts))
	if err != nil || origin.host == "" || stamp < time.Now().Unix()-90 || stamp > time.Now().Unix()+90 || !hmac.Equal([]byte(expected), []byte(provided)) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx := context.WithValue(r.Context(), blobOriginKey{}, origin)
	data := []byte("memos-eo blob healthcheck v1")
	key := blobDigest(data)
	if err := b.put(ctx, key, data); err != nil {
		message := "Blob write failed"
		if strings.HasPrefix(err.Error(), "Blob origin") || strings.HasPrefix(err.Error(), "blob service PUT: HTTP ") {
			message = err.Error()
		}
		http.Error(w, message, http.StatusFailedDependency)
		return
	}
	if _, err := b.get(ctx, key); err != nil {
		http.Error(w, "Blob read failed", http.StatusFailedDependency)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (b *blobStore) sign(r *http.Request, key string) string {
	origin := r.Context().Value(blobOriginKey{}).(blobOrigin)
	for _, cookie := range origin.cookies {
		r.AddCookie(cookie)
	}
	var random [16]byte
	rand.Read(random[:])
	nonce := hex.EncodeToString(random[:])
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	suffix := "\n" + origin.host + "\n" + key + "\n" + stamp + "\n" + nonce
	r.Header.Set("X-Memos-Nonce", nonce)
	r.Header.Set("X-Memos-Time", stamp)
	r.Header.Set("X-Memos-Signature", hex.EncodeToString(mac(b.signingKey, r.Method+suffix)))
	return suffix
}

// Confirm that the target is this project's Node runtime before sending private bytes.
func (b *blobStore) verifyOrigin(ctx context.Context, endpoint string) error {
	var challenge [32]byte
	rand.Read(challenge[:])
	key := hex.EncodeToString(challenge[:])
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+key, nil)
	if err != nil {
		return err
	}
	suffix := b.sign(r, key)
	res, err := b.client.Do(r)
	if err != nil {
		return errors.New("Blob origin unavailable")
	}
	defer res.Body.Close()
	proof, err := io.ReadAll(io.LimitReader(res.Body, 65))
	expected := hex.EncodeToString(mac(b.signingKey, "proof"+suffix))
	if res.StatusCode != 200 {
		return errors.New("Blob origin HTTP " + strconv.Itoa(res.StatusCode))
	}
	if err != nil || !hmac.Equal(proof, []byte(expected)) {
		return errors.New("Blob origin verification failed")
	}
	return nil
}
