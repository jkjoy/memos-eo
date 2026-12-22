package makerspg

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/usememos/memos/proto/gen/api/apiconnect"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCustomDomainAttachmentRetry(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	const host, alias = "notes.example.com", "second.example.org"
	const upload = apiconnect.AttachmentServiceUploadAttachmentProcedure
	remote, err := newAPI("https://db.example.com", "sk_fixture")
	require.NoError(t, err)
	objects := integratedStore(remote.key)
	h := &handler{remote: remote, objects: objects}
	t.Cleanup(h.reset)

	// A single warm instance with no competing writers.
	var revision int
	stored := make(map[string][]byte)
	var lastKey, lastHost string
	var writes int
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.URL.Path {
		case "/rest/v1/rpc/memos_pull":
			fmt.Fprintf(w, `{"revision":%d,"rows":[],"sequences":{}}`, revision)
		case "/rest/v1/rpc/memos_commit":
			revision++
			fmt.Fprint(w, revision)
		default:
			require.Contains(t, []string{host, alias}, r.URL.Host)
			lastHost = r.URL.Host
			require.NotEmpty(t, r.Header.Get("X-Memos-Signature"))
			key := strings.TrimPrefix(r.URL.Path, "/objects/")
			switch r.Method {
			case "POST":
				msg := strings.Join([]string{"proof", r.URL.Host, key, r.Header.Get("X-Memos-Time"), r.Header.Get("X-Memos-Nonce")}, "\n")
				fmt.Fprint(w, hex.EncodeToString(mac(objects.signingKey, msg)))
			case "PUT":
				writes++
				if writes == 1 {
					w.WriteHeader(http.StatusBadGateway)
					break
				}
				data, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, key, blobDigest(data))
				stored[key] = data
				lastKey = key
				w.WriteHeader(http.StatusNoContent)
			case "GET":
				require.Contains(t, stored, key)
				w.Write(stored[key])
			default:
				t.Fatalf("unexpected object request: %s", r.Method)
			}
		}
		return w.Result(), nil
	})
	remote.client.Transport, objects.client.Transport = transport, transport

	token := ""
	call := func(method, domain, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("eo-pages-host", domain)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, want, w.Code, "%s %s: %s", method, path, w.Body.String())
		return w.Body.Bytes()
	}
	call("GET", "localhost:9000", "/healthz", "", 200)
	const credentials = `{"username":"eotester","password":"test-only!98245A"}`
	call("POST", host, "/api/users", credentials, 200)
	var auth struct{ AccessToken string }
	require.NoError(t, json.Unmarshal(call("POST", host, "/api/auth/signin", `{"passwordCredentials":`+credentials+`}`, 200), &auth))
	token = auth.AccessToken
	require.NotEmpty(t, token)
	call("PATCH", host, "/api/instance/settings/STORAGE", `{"storageSetting":{"storageType":"LOCAL"}}`, 200)

	var photo bytes.Buffer
	require.NoError(t, jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 800, 400)), nil))
	spec := fmt.Sprintf(`{"spec":{"attachment":{"filename":"10.jpg","type":"image/jpeg"},"totalSize":"%d"}}`, photo.Len())
	refusal := call("POST", "localhost:9000", upload, spec, 400)
	require.Contains(t, string(refusal), "eo-pages-host")
	require.Contains(t, string(refusal), "failed_precondition")
	refusal = call("POST", "localhost:9000", "/api/attachments", `{"filename":"test.txt","content":"SGVsbG8="}`, 400)
	require.Contains(t, string(refusal), "eo-pages-host")
	require.Zero(t, writes)

	var start struct{ UploadID string }
	require.NoError(t, json.Unmarshal(call("POST", host, upload, spec, 200), &start))
	require.NotEmpty(t, start.UploadID)
	finish := fmt.Sprintf(`{"uploadId":"%s","data":"%s","finishWrite":true}`, start.UploadID, base64.StdEncoding.EncodeToString(photo.Bytes()))
	call("POST", host, upload, finish, 503)
	var result struct{ Attachment struct{ Name string } }
	finished := call("POST", host, upload, finish, 200)
	require.NoError(t, json.Unmarshal(finished, &result))
	require.Equal(t, 2, writes)
	require.NotEmpty(t, result.Attachment.Name)
	require.Equal(t, host, lastHost)
	path := "/file/" + result.Attachment.Name + "/10.jpg"
	// A failed read must not discard the completed upload's idempotent reply.
	call("GET", "localhost:9000", path+"?thumbnail=true", "", 503)
	require.JSONEq(t, string(finished), string(call("POST", host, upload, finish, 200)))
	require.Equal(t, 2, writes)
	require.Equal(t, stored[lastKey], call("GET", alias, path, "", 200))
	require.Equal(t, alias, lastHost)
	thumb := call("GET", host, path+"?thumbnail=true", "", 200)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(thumb))
	require.NoError(t, err)
	require.Equal(t, 600, cfg.Width)
	require.Equal(t, host, lastHost)

	var other struct{ Name string }
	created := call("POST", alias, "/api/attachments", `{"filename":"test.txt","content":"SGVsbG8="}`, 200)
	require.NoError(t, json.Unmarshal(created, &other))
	require.Equal(t, alias, lastHost)
	require.Equal(t, "Hello", string(call("GET", host, "/file/"+other.Name+"/test.txt", "", 200)))
	require.Equal(t, host, lastHost)
}
