package makerspg

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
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
var siteHost = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Makers supplies the external domain in eo-pages-host. It is only a
// candidate until the matching Node function proves it holds the binding.
func originFor(r *http.Request, instance string) blobOrigin {
	edge := r.Header.Values("eo-pages-host")
	host := r.Host
	if len(edge) > 1 {
		return blobOrigin{}
	}
	if len(edge) == 1 {
		host = edge[0]
	}
	host = strings.ToLower(strings.TrimSuffix(host, ":443"))
	if len(host) > 253 || !siteHost.MatchString(host) {
		return blobOrigin{}
	}
	// A raw Host header alone cannot opt a new domain into discovery.
	if len(edge) == 0 && !presetHost.MatchString(host) {
		u, err := url.Parse(strings.TrimSpace(instance))
		if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") || !strings.EqualFold(u.Hostname(), host) {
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
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" {
			return nil, errBlobOrigin
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errors.New("Blob origin lookup failed")
		}
		// Dial only checked IPs through the platform dialer. TLS still
		// verifies the hostname from the request URL.
		for _, ip := range ips {
			if !publicBlobIP(ip) {
				return nil, errBlobOrigin
			}
		}
		for _, ip := range ips {
			conn, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, errors.New("Blob origin unavailable")
	}
	return &blobStore{
		signingKey: mac([]byte(secret), "memos-eo/blob/v1"),
		client: &http.Client{
			Transport:     transport,
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func publicBlobIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() {
		return netip.MustParsePrefix("2000::/3").Contains(ip)
	}
	return !netip.MustParsePrefix("0.0.0.0/8").Contains(ip) &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(ip) &&
		!netip.MustParsePrefix("240.0.0.0/4").Contains(ip)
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

// Confirm the Node runtime before sending private bytes or an object digest.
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
