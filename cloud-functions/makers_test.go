package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBinding(t *testing.T) {
	t.Setenv("MY_PG_URL", "https://example.invalid")
	t.Setenv("MY_PG_SECRET_KEY", "pk_not_allowed")
	if _, err := configuredHandler(); err == nil {
		t.Fatal("accepted publishable key")
	}
	t.Setenv("MY_PG_SECRET_KEY", "sk_fixture")
	t.Setenv("MY_PG_URL", "http://example.invalid")
	if _, err := configuredHandler(); err == nil {
		t.Fatal("accepted plaintext transport")
	}
}

// The TLS fixture emulates only the PostgREST wire format. PostgreSQL executes
// both actual migration functions under service_role.
func testMakers(t *testing.T, dsn string) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema, err := os.ReadFile("../db/migrations/0001_memos.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = db.Exec(string(schema)); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{"anon", "authenticated"} {
		if _, err = db.Exec("SET ROLE " + role); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(`select public.memos_pull(0,'',0)`); err == nil {
			t.Fatal("public RPC access")
		}
		if _, err = db.Exec(`select * from public.memos_records`); err == nil {
			t.Fatal("public table access")
		}
		if _, err = db.Exec("RESET ROLE"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec("SET ROLE service_role"); err != nil {
		t.Fatal(err)
	}
	var fault atomic.Int32
	var blobStored atomic.Bool
	const blobToken = "testonlyfixturetoken000000000000000000"
	rpc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/objects/185f8db32271fe25f561a6fc938b2e264306ec304eda518007d1764826381969" && r.Header.Get("Authorization") == "Bearer "+blobToken {
			if r.Method == "PUT" {
				blobStored.Store(true)
				w.WriteHeader(204)
				return
			}
			if r.Method == "GET" && blobStored.Load() {
				_, _ = w.Write([]byte("Hello"))
				return
			}
		}
		if r.Method != "POST" || r.Header.Get("apikey") != "sk_fixture" || r.Header.Get("Authorization") != "Bearer sk_fixture" {
			w.WriteHeader(403)
			return
		}
		var args map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		var out string
		var err error
		switch r.URL.Path {
		case "/rest/v1/rpc/memos_pull":
			err = db.QueryRow(`select public.memos_pull(($1::jsonb->>'since_rev')::bigint,$1::jsonb->>'after_kind',($1::jsonb->>'after_id')::bigint)`, jsonText(args)).Scan(&out)
		case "/rest/v1/rpc/memos_commit":
			switch fault.Load() {
			case 1:
				w.WriteHeader(503)
				return
			case 2:
				_, _ = w.Write([]byte("-1"))
				return
			}
			err = db.QueryRow(`select public.memos_commit($1,$2,$3)`, string(args["expected_rev"]), string(args["changes"]), string(args["counters"])).Scan(&out)
		default:
			w.WriteHeader(404)
			return
		}
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(out))
	}))
	defer rpc.Close()
	original := http.DefaultTransport
	http.DefaultTransport = rpc.Client().Transport
	defer func() { http.DefaultTransport = original }()
	t.Setenv("MY_PG_URL", rpc.URL)
	t.Setenv("MY_PG_SECRET_KEY", "sk_fixture")
	t.Setenv("MEMOS_BLOB_ENDPOINT", "")
	t.Setenv("MEMOS_BLOB_TOKEN", "")
	if os.Getenv("EO_TEST_BLOB") == "1" {
		t.Setenv("MEMOS_BLOB_ENDPOINT", rpc.URL)
		t.Setenv("MEMOS_BLOB_TOKEN", blobToken)
	}
	t.Setenv("MEMOS_INSTANCE_URL", "")
	open := func() http.Handler {
		h, err := configuredHandler()
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	verifyAPI(t, open(), open)
	if os.Getenv("EO_TEST_BLOB") == "1" && !blobStored.Load() {
		t.Fatal("attachment did not use Blob")
	}
	h := open()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/healthz", nil))
	for i, status := range []int{503, 409} {
		fault.Store(int32(i + 1))
		r := httptest.NewRequest("POST", "/api/auth/signin", strings.NewReader(`{"passwordCredentials":{"username":"eotester","password":"test-only!98245A"}}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "accessToken") {
			t.Fatalf("commit failure leaked success: %d", w.Code)
		}
		fault.Store(0)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
		if w.Code != 200 {
			t.Fatal("recovery failed")
		}
	}
	var rev int64
	if err = db.QueryRow(`select public.memos_commit(0,'[]','{}')`).Scan(&rev); err != nil || rev != -1 {
		t.Fatalf("stale revision accepted: %d %v", rev, err)
	}
	if err = db.QueryRow(`select revision from public.memos_head`).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`select public.memos_commit($1,'[{"kind":"not_a_table","rid":2,"body":{}}]','{}')`, rev); err == nil {
		t.Fatal("accepted malformed batch")
	}
	var after int64
	if err = db.QueryRow(`select revision from public.memos_head`).Scan(&after); err != nil || rev != after {
		t.Fatal("transaction not rolled back")
	}
	if _, err = db.Exec(`select public.memos_commit($1,(select jsonb_agg(jsonb_build_object('kind','system_setting','rid',n,'body',jsonb_build_object('name','TEST'||n,'value','{}','description',''))) from generate_series(500,610)n),(select sequences from public.memos_head))`, rev); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	open().ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 200 {
		t.Fatal("multi-page bootstrap failed")
	}
	peer, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if _, err = peer.Exec("SET ROLE service_role"); err != nil {
		t.Fatal(err)
	}
	results := make(chan int64, 2)
	for _, conn := range []*sql.DB{db, peer} {
		go func() {
			var got int64
			if err := conn.QueryRow(`select public.memos_commit($1,'[]',(select sequences from public.memos_head))`, rev+1).Scan(&got); err != nil {
				t.Error(err)
			}
			results <- got
		}()
	}
	a, b := <-results, <-results
	if !(a == rev+2 && b == -1 || b == rev+2 && a == -1) {
		t.Fatalf("expected one winner, got %d %d", a, b)
	}
}

func jsonText(v any) string { b, _ := json.Marshal(v); return string(b) }
