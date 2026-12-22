package makerspg

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/usememos/memos/internal/profile"
	"github.com/usememos/memos/proto/gen/api/apiconnect"
	"github.com/usememos/memos/server"
	"github.com/usememos/memos/server/frontend"
	"github.com/usememos/memos/store"
	"github.com/usememos/memos/store/db/sqlite"
)

type handler struct {
	mu          sync.Mutex
	remote      *api
	objects     *blobStore
	instanceURL string
	local       *projection
	app         *server.Server
}

// New binds the Makers service credentials without passing them to Memos or its client.
func New(endpoint, key, instanceURL, blobEndpoint, token string) (http.Handler, error) {
	remote, err := newAPI(endpoint, key)
	if err != nil {
		return nil, err
	}
	h := &handler{remote: remote, instanceURL: instanceURL}
	if blobEndpoint == "" && token == "" {
		h.objects = integratedStore(remote.key)
	} else {
		h.objects, err = newBlobStore(blobEndpoint, token)
		if err != nil {
			return nil, err
		}
	}
	static := frontend.NewFrontendService(nil, nil).Handler(h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && r.Method == http.MethodGet && r.Header.Get("X-Memos-Blob-Check") != "" && h.objects.signingKey != nil {
			h.objects.checkBlob(w, r, originFor(r, h.instanceURL))
			return
		}
		switch r.URL.Path {
		case "/api/sse":
			w.WriteHeader(http.StatusNoContent)
		case "/healthz", "/sitemap.xml", "/robots.txt", "/mcp":
			h.ServeHTTP(w, r)
		default:
			static.ServeHTTP(w, r)
		}
	}), nil
}

func (h *handler) reset() {
	if h.app != nil {
		h.app.Shutdown(context.Background())
	}
	h.app = nil
	h.local = nil
}

func (h *handler) sync(ctx context.Context) error {
	if h.app != nil {
		// Late background work cannot be applied over a newer remote revision.
		dirty, err := h.local.dirty(ctx)
		if err != nil {
			return err
		}
		if dirty {
			h.reset()
		}
	}
	var since int64
	if h.local != nil {
		since = h.local.revision
	}
	remote, err := h.remote.pull(ctx, since)
	if err != nil {
		return err
	}
	if h.local != nil {
		return h.local.apply(ctx, remote)
	}
	p := &profile.Profile{Serverless: true, Driver: "sqlite", DSN: ":memory:", Data: os.TempDir(), Port: 9000, InstanceURL: h.instanceURL, RateLimit: true, TrustedProxies: []string{"none"}, Version: "26.12.0-rc.2", Commit: "fa8a258ed4f6c726e42f3622fb1daf1e2e7f24a9"}
	if err = p.Validate(); err != nil {
		return err
	}
	driver, err := sqlite.NewDB(p)
	if err != nil {
		return err
	}
	driver.GetDB().SetMaxOpenConns(1)
	st := store.New(files{driver, h.objects}, p)
	defer func() {
		if h.app == nil {
			_ = st.Close()
		}
	}()
	if err = st.Migrate(ctx); err != nil {
		return err
	}
	local, err := project(ctx, driver.GetDB(), remote.Revision == 0)
	if err != nil {
		return err
	}
	if err = local.apply(ctx, remote); err != nil {
		return err
	}
	app, err := server.NewServer(context.Background(), p, st)
	if err != nil {
		return err
	}
	h.app, h.local = app, local
	return local.commit(ctx, h.remote)
}

// Delay headers (including Set-Cookie) until the PostgreSQL transaction succeeds.
type response struct {
	bytes.Buffer
	headers http.Header
	status  int
}

func (b *response) Header() http.Header { return b.headers }
func (b *response) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}
func (b *response) Write(data []byte) (int, error) { b.WriteHeader(200); return b.Buffer.Write(data) }

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	valid := false
	defer func() {
		if !valid {
			h.reset()
		}
	}()
	ctx := context.WithValue(r.Context(), blobOriginKey{}, originFor(r, h.instanceURL))
	r = r.WithContext(ctx)
	err := h.sync(ctx)
	if errors.Is(err, errConflict) {
		h.reset()
		err = h.sync(ctx)
	}
	b := &response{headers: make(http.Header)}
	if err == nil {
		h.app.ServeHTTP(b, r)
		if b.status >= 500 {
			// A Blob failure can leave an upload waiting for the same chunk.
			// Shutdown deletes every session, including unrelated uploads.
			// Never reuse a projection with uncommitted changes.
			if r.URL.Path == apiconnect.AttachmentServiceUploadAttachmentProcedure ||
				r.URL.Path == "/api/attachments:upload" || strings.HasPrefix(r.URL.Path, "/file/attachments/") {
				dirty, checkErr := h.local.dirty(ctx)
				valid = checkErr == nil && !dirty
			}
			err = errors.New("Memos request failed")
		} else {
			err = h.local.commit(ctx, h.remote)
		}
	}
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		status := http.StatusServiceUnavailable
		if errors.Is(err, errConflict) {
			status = http.StatusConflict
		}
		slog.Warn("Makers request not acknowledged", "status", status, "errorType", errorKind(err))
		http.Error(w, http.StatusText(status), status)
		return
	}
	valid = true
	for key, values := range b.headers {
		w.Header()[key] = values
	}
	if b.status != 0 {
		w.WriteHeader(b.status)
	}
	_, _ = w.Write(b.Bytes())
}

func errorKind(err error) string {
	if strings.HasPrefix(err.Error(), "Makers ") {
		return err.Error()
	}
	return "local projection or upstream service error"
}
