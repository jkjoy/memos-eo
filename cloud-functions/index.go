package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/usememos/memos/internal/profile"
	"github.com/usememos/memos/server"
	"github.com/usememos/memos/server/makerspg"
	"github.com/usememos/memos/store"
	"github.com/usememos/memos/store/db/postgres"
)

func main() {
	app, err := configuredHandler()
	if err != nil {
		log.Fatal(err)
	}
	r := chi.NewRouter()
	r.Handle("/*", app)
	log.Fatal(http.ListenAndServe(":9000", r))
}

func configuredHandler() (http.Handler, error) {
	url, key := os.Getenv("MY_PG_URL"), os.Getenv("MY_PG_SECRET_KEY")
	if url != "" || key != "" || os.Getenv("MY_PG_PUBLISHABLE_KEY") != "" {
		return makerspg.New(url, key, os.Getenv("MEMOS_INSTANCE_URL"), os.Getenv("MEMOS_BLOB_ENDPOINT"), os.Getenv("MEMOS_BLOB_TOKEN"))
	}
	dsn := os.Getenv("MEMOS_DSN")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	return openMemos(dsn, os.Getenv("MEMOS_INSTANCE_URL"))
}

func openMemos(dsn, instanceURL string) (*server.Server, error) {
	if dsn == "" {
		return nil, errors.New("set MEMOS_DSN or DATABASE_URL to a PostgreSQL connection string")
	}
	p := &profile.Profile{
		Serverless: true, Driver: "postgres", DSN: dsn, Data: os.TempDir(), Port: 9000,
		InstanceURL: instanceURL, RateLimit: true, TrustedProxies: []string{"none"},
		Version: "26.12.0-rc.2", Commit: "fa8a258ed4f6c726e42f3622fb1daf1e2e7f24a9",
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	driver, err := postgres.NewDB(p)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL configuration")
	}
	db := driver.GetDB()
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(time.Minute)
	db.SetConnMaxLifetime(15 * time.Minute)
	st := store.New(driver, p)
	ready := false
	defer func() {
		if !ready {
			_ = st.Close()
		}
	}()

	// Serialize schema migration and the first signing-key creation across cold starts.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(613205019)"); err != nil {
		return nil, err
	}
	if err = st.Migrate(ctx); err != nil {
		return nil, err
	}
	app, err := server.NewServer(context.Background(), p, st)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	ready = true
	return app, nil
}
