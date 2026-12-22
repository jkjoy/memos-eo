// Package makerspg persists Memos records through the Makers PostgREST Data API.
package makerspg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type record struct {
	Kind string         `json:"kind"`
	ID   int64          `json:"rid"`
	Body map[string]any `json:"body"`
}
type page struct {
	Revision  int64            `json:"revision"`
	Rows      []record         `json:"rows"`
	More      bool             `json:"more"`
	Sequences map[string]int64 `json:"sequences"`
}
type api struct {
	endpoint, key string
	client        *http.Client
}

func newAPI(endpoint, key string) (*api, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(key, "sk_") || len(key) <= 3 {
		return nil, errors.New("bind Makers PostgreSQL: HTTPS MY_PG_URL and server-side MY_PG_SECRET_KEY required")
	}
	base := strings.TrimSuffix(strings.TrimRight(endpoint, "/"), "/rest/v1")
	return &api{base + "/rest/v1/rpc/", key, &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (a *api) call(ctx context.Context, fn string, args any, out any) error {
	data, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", a.endpoint+fn, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("apikey", a.key)
	req.Header.Set("Authorization", "Bearer "+a.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return errors.New("Makers Data API unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Makers %s HTTP %d", fn, resp.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 16<<20))
	dec.UseNumber()
	if err = dec.Decode(out); err != nil {
		return errors.New("invalid Makers RPC response")
	}
	return nil
}

var errConflict = errors.New("Makers revision changed")

func (a *api) pull(ctx context.Context, since int64) (page, error) {
	var all page
	var last record
	for {
		var p page
		err := a.call(ctx, "memos_pull", map[string]any{"since_rev": since, "after_kind": last.Kind, "after_id": last.ID}, &p)
		if err != nil {
			return page{}, err
		}
		if p.Rows == nil || p.Sequences == nil || p.Revision < since || (p.More && len(p.Rows) == 0) {
			return page{}, errors.New("invalid Makers page")
		}
		if last.Kind != "" && all.Revision != p.Revision {
			return page{}, errConflict
		}
		all.Revision = p.Revision
		all.Sequences = p.Sequences
		all.Rows = append(all.Rows, p.Rows...)
		if !p.More {
			return all, nil
		}
		last = p.Rows[len(p.Rows)-1]
	}
}
