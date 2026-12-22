package makerspg

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Only these local schema identifiers enter SQL. Remote rows supply values, never SQL.
var kinds = []string{"system_setting", "user", "user_setting", "space", "space_member", "memo", "memo_relation", "attachment", "idp", "inbox", "reaction", "memo_share", "user_identity", "memo_embedding"}

type projection struct {
	db       *sql.DB
	columns  map[string][]string
	revision int64
}

// The upstream store evaluates its SQL and multi-step transactions on an ephemeral
// projection. Triggers collect only touched records, including cascading deletes.
func project(ctx context.Context, db *sql.DB, fresh bool) (*projection, error) {
	p := &projection{db: db, columns: map[string][]string{}}
	if _, err := db.ExecContext(ctx, `CREATE TABLE eo_dirty (kind TEXT,rid INTEGER,PRIMARY KEY(kind,rid))`); err != nil {
		return nil, err
	}
	for _, k := range kinds {
		rows, err := db.QueryContext(ctx, `SELECT * FROM "`+k+`" LIMIT 0`)
		if err != nil {
			return nil, err
		}
		fields, err := rows.Columns()
		rows.Close()
		if err != nil {
			return nil, err
		}
		p.columns[k] = fields
		if !fresh {
			if _, err = db.ExecContext(ctx, `DELETE FROM "`+k+`"`); err != nil {
				return nil, err
			}
		}
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			source := "NEW"
			if op == "DELETE" {
				source = "OLD"
			}
			stmt := fmt.Sprintf(`CREATE TRIGGER eo_%s_%s AFTER %s ON "%s" BEGIN INSERT INTO eo_dirty VALUES('%s',%s.rowid) ON CONFLICT DO NOTHING; END`, k, op, op, k, k, source)
			if _, err = db.ExecContext(ctx, stmt); err != nil {
				return nil, err
			}
		}
		if fresh {
			if _, err = db.ExecContext(ctx, `INSERT INTO eo_dirty SELECT ?,rowid FROM "`+k+`"`, k); err != nil {
				return nil, err
			}
		}
	}
	return p, nil
}

func binaryField(kind, col string) bool {
	return kind == "attachment" && col == "blob" || kind == "memo_embedding" && col == "embedding"
}

func (p *projection) apply(ctx context.Context, remote page) error {
	if remote.Revision == p.revision {
		return nil
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Remove old versions first, so unique values can move between records.
	for _, r := range remote.Rows {
		if p.columns[r.Kind] == nil {
			return errors.New("unsupported record type")
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM "`+r.Kind+`" WHERE rowid=?`, r.ID); err != nil {
			return err
		}
	}
	for _, r := range remote.Rows {
		if r.Body == nil {
			continue
		}
		cols := p.columns[r.Kind]
		args := []any{r.ID}
		for _, col := range cols {
			v, ok := r.Body[col]
			if !ok {
				return errors.New("incomplete record")
			}
			switch value := v.(type) {
			case json.Number:
				v, err = value.Int64()
			case string:
				if binaryField(r.Kind, col) {
					v, err = base64.StdEncoding.DecodeString(value)
				}
			case nil:
			default:
				return errors.New("unexpected record value")
			}
			if err != nil {
				return err
			}
			args = append(args, v)
		}
		stmt := `INSERT INTO "` + r.Kind + `"(rowid,"` + strings.Join(cols, `","`) + `") VALUES (?` + strings.Repeat(",?", len(cols)) + `)`
		if _, err = tx.ExecContext(ctx, stmt, args...); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM sqlite_sequence`); err != nil {
		return err
	}
	for k, seq := range remote.Sequences {
		if _, err = tx.ExecContext(ctx, `INSERT INTO sqlite_sequence(name,seq) VALUES(?,?)`, k, seq); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM eo_dirty`); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	p.revision = remote.Revision
	return nil
}

func (p *projection) dirty(ctx context.Context) (bool, error) {
	var dirty bool
	err := p.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM eo_dirty)").Scan(&dirty)
	return dirty, err
}

func (p *projection) changes(ctx context.Context, tx *sql.Tx) ([]record, error) {
	rows, err := tx.QueryContext(ctx, `SELECT kind,rid FROM eo_dirty ORDER BY kind,rid`)
	if err != nil {
		return nil, err
	}
	var changes []record
	for rows.Next() {
		var r record
		if err = rows.Scan(&r.Kind, &r.ID); err != nil {
			rows.Close()
			return nil, err
		}
		changes = append(changes, r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for i := range changes {
		r := &changes[i]
		cols := p.columns[r.Kind]
		if cols == nil {
			return nil, errors.New("unknown local table")
		}
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for j := range values {
			ptrs[j] = &values[j]
		}
		err = tx.QueryRowContext(ctx, `SELECT * FROM "`+r.Kind+`" WHERE rowid=?`, r.ID).Scan(ptrs...)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		r.Body = map[string]any{}
		for j, col := range cols {
			v := values[j]
			if b, ok := v.([]byte); ok && !binaryField(r.Kind, col) {
				v = string(b)
			}
			r.Body[col] = v
		}
	}
	return changes, nil
}

func (p *projection) commit(ctx context.Context, a *api) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changes, err := p.changes(ctx, tx)
	if err != nil || len(changes) == 0 {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT name,seq FROM sqlite_sequence`)
	if err != nil {
		return err
	}
	seq := map[string]int64{}
	for rows.Next() {
		var k string
		var n int64
		if err = rows.Scan(&k, &n); err != nil {
			rows.Close()
			return err
		}
		seq[k] = n
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	var next int64
	if err = a.call(ctx, "memos_commit", map[string]any{"expected_rev": p.revision, "changes": changes, "counters": seq}, &next); err != nil {
		return err
	}
	if next == -1 {
		return errConflict
	}
	if next != p.revision+1 {
		return errors.New("invalid commit acknowledgement")
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM eo_dirty`); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	p.revision = next
	return nil
}
