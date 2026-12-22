package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/usememos/memos/store"
)

func TestNoDatabase(t *testing.T) {
	if _, err := openMemos("", ""); err == nil {
		t.Fatal("missing DSN must fail closed")
	}
}

func TestPostgres(t *testing.T) {
	dsn := os.Getenv("EO_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set EO_TEST_POSTGRES_URL on an isolated test cluster with CREATEDB")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		t.Fatal("expected a PostgreSQL URL")
	}
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := fmt.Sprintf("eo_test_%d", time.Now().UnixNano())
	if _, err = admin.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec("DROP DATABASE " + name); err != nil {
			t.Error(err)
		}
	}()
	u.Path = "/" + name
	u.RawPath = ""
	if os.Getenv("EO_TEST_MAKERS") == "1" {
		t.Run("Makers", func(t *testing.T) { testMakers(t, u.String()) })
		return
	}
	app, err := openMemos(u.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Shutdown(t.Context())
	cfg, err := app.Store.GetInstanceStorageSetting(t.Context())
	if err != nil || store.GetDefaultStorage(cfg).GetId() != "database" {
		t.Fatalf("storage: %v %v", cfg, err)
	}
	t.Run("Direct", func(t *testing.T) {
		verifyAPI(t, app, func() http.Handler {
			other, err := openMemos(u.String(), "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { other.Shutdown(t.Context()) })
			return other
		})
	})
}

func verifyAPI(t *testing.T, app http.Handler, reopen func() http.Handler) {
	r := chi.NewRouter()
	r.Handle("/*", app)
	ts := httptest.NewServer(r)
	defer ts.Close()
	token := ""
	call := func(method, path, body string) map[string]any {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode/100 != 2 {
			t.Fatalf("%s %s %d: %s", method, path, resp.StatusCode, data)
		}
		var result map[string]any
		if strings.HasPrefix(path, "/file/attachments/") && string(data) != "Hello" {
			t.Fatal("invalid attachment content")
		}
		if path == "/" && os.Getenv("EO_TEST_WEB") == "1" {
			match := regexp.MustCompile(`src="(/assets/[^" ]+\.js)"`).FindSubmatch(data)
			if len(match) != 2 {
				t.Fatal("missing release bundle; run pnpm release in web/")
			}
			asset, err := ts.Client().Get(ts.URL + string(match[1]))
			if err != nil {
				t.Fatal(err)
			}
			defer asset.Body.Close()
			if asset.StatusCode != 200 || !strings.Contains(asset.Header.Get("Content-Type"), "javascript") {
				t.Fatal("unavailable JavaScript bundle")
			}
		}
		if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") && len(data) > 0 {
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	call("GET", "/healthz", "")
	call("GET", "/", "")
	credentials := `{"username":"eotester","password":"test-only!98245A"}`
	call("POST", "/api/users", credentials)
	token, _ = call("POST", "/api/auth/signin", `{"passwordCredentials":`+credentials+`}`)["accessToken"].(string)
	if token == "" {
		t.Fatal("missing token")
	}
	call("GET", "/api/auth/me", "")
	memo := call("POST", "/api/memos", `{"content":"#test 云函数","visibility":"PRIVATE"}`)
	path := "/api/" + memo["name"].(string)
	call("PATCH", path+"?updateMask=content", `{"content":"edited"}`)
	file := call("POST", "/api/attachments", `{"filename":"note.txt","type":"text/plain","content":"SGVsbG8="}`)
	first := ts
	second := httptest.NewServer(reopen())
	defer second.Close()
	ts = second
	if call("GET", path, "")["content"] != "edited" {
		t.Fatal("memo not persisted")
	}
	if len(call("GET", "/api/memos", "")["memos"].([]any)) != 1 {
		t.Fatal("list mismatch")
	}
	if len(call("GET", "/api/attachments", "")["attachments"].([]any)) != 1 {
		t.Fatal("attachment missing")
	}
	call("GET", "/file/"+file["name"].(string)+"/note.txt", "")
	call("POST", "/memos.api.MemoService/ListMemos", `{}`)
	resp, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 4 {
		t.Fatal("anonymous read was not rejected")
	}
	call("DELETE", path, "")
	ts = first
	if items, _ := call("GET", "/api/memos", "")["memos"].([]any); len(items) != 0 {
		t.Fatal("stale deleted memo")
	}
}
