package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"strings"
	"time"

	"agentworkspace/internal/domain"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type repository struct {
	ctx         context.Context
	tx          *sql.Tx
	searchDirty *bool
}

var _ domain.Store = (*Store)(nil)
var _ domain.Transaction = repository{}

func (s *Store) View(ctx context.Context, fn func(domain.Reader) error) error {
	tx, err := s.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()
	return fn(repository{ctx: ctx, tx: tx})
}

func (s *Store) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()
	var searchDirty bool
	r := repository{ctx: ctx, tx: tx, searchDirty: &searchDirty}
	if err := fn(r); err != nil {
		return err
	}
	if err := r.syncSearchIndex(); err != nil {
		return err
	}
	return dbError(tx.Commit())
}

func dbError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NotFound
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		code := sqliteErr.Code()
		switch code {
		case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_TRIGGER:
			return domain.Conflict
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY, sqlite3.SQLITE_CONSTRAINT_CHECK, sqlite3.SQLITE_CONSTRAINT_NOTNULL, sqlite3.SQLITE_CONSTRAINT_DATATYPE:
			return domain.Invalid
		}
		switch code & 255 {
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			return domain.Unavailable
		case sqlite3.SQLITE_CONSTRAINT:
			return domain.Invalid
		}
	}
	return fmt.Errorf("%w：%w", domain.Internal, err)
}

type scanner interface {
	Scan(...any) error
}

type decode[T any] func(scanner) (T, error)

func readOne[T any](r repository, scan decode[T], query string, args ...any) (T, error) {
	value, err := scan(r.tx.QueryRowContext(r.ctx, query, args...))
	return value, dbError(err)
}

func readList[T any](r repository, scan decode[T], query string, args ...any) ([]T, error) {
	rows, err := r.tx.QueryContext(r.ctx, query, args...)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	items := make([]T, 0)
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, dbError(err)
		}
		items = append(items, value)
	}
	return items, dbError(rows.Err())
}

const defaultLimit = 50
const maxLimit = 200

func limit(n int) int {
	if n <= 0 {
		return defaultLimit
	}
	return min(n, maxLimit)
}

func readPage[T any](r repository, scan decode[T], q domain.PageQuery, cursor func(T) []string, query, columns string, args ...any) (domain.Page[T], error) {
	n := limit(q.Limit)
	fields := strings.Split(columns, ", ")
	order := strings.Join(fields, " DESC, ") + " DESC"
	if q.Before != "" {
		raw, err := base64.RawURLEncoding.DecodeString(q.Before)
		var key []string
		if err != nil || json.Unmarshal(raw, &key) != nil || len(key) != len(fields) {
			return domain.Page[T]{}, domain.Invalid
		}
		query += " AND (" + columns + ") < (" + placeholders(len(key)) + ")"
		for _, item := range key {
			args = append(args, item)
		}
	}
	items, err := readList(r, scan, query+" ORDER BY "+order+" LIMIT ?", append(args, n+1)...)
	return pageResult(items, n, cursor), err
}

func pageResult[T any](items []T, n int, cursor func(T) []string) domain.Page[T] {
	if len(items) <= n {
		return domain.Page[T]{Items: items}
	}
	key, _ := json.Marshal(cursor(items[n-1]))
	return domain.Page[T]{Items: items[:n], NextCursor: base64.RawURLEncoding.EncodeToString(key)}
}

func timeKey(t time.Time, id domain.ID) []string {
	return []string{stamp(t), string(id)}
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

func (r repository) exec(query string, args ...any) error {
	_, err := r.tx.ExecContext(r.ctx, query, args...)
	return dbError(err)
}

func (r repository) change(query string, missing domain.Code, args ...any) error {
	res, err := r.tx.ExecContext(r.ctx, query, args...)
	if err != nil {
		return dbError(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return dbError(err)
	}
	if n == 0 {
		return missing
	}
	return nil
}

func stamp(t time.Time) string {
	return t.UTC().Format(timestampLayout)
}

func optionalTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return stamp(*t)
}

func nullZero[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

type timeValue struct {
	required *time.Time
	optional **time.Time
}

func (v timeValue) Scan(src any) error {
	if src == nil && v.optional != nil {
		*v.optional = nil
		return nil
	}
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("时间戳类型无效：%T", src)
	}
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return err
	}
	if v.optional != nil {
		*v.optional = &t
	} else {
		*v.required = t
	}
	return nil
}

func when(t *time.Time) timeValue       { return timeValue{required: t} }
func maybeWhen(t **time.Time) timeValue { return timeValue{optional: t} }

type jsonValue[T any] struct{ target *T }

func (v jsonValue[T]) Scan(src any) error {
	if src == nil || src == "" {
		return nil
	}
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("JSON 数据类型无效：%T", src)
	}
	return json.Unmarshal([]byte(text), v.target)
}

func jsonInto[T any](v *T) jsonValue[T] { return jsonValue[T]{v} }

func asJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

func jsonArray[T any](items []T) string {
	if items == nil {
		return "[]"
	}
	return asJSON(items)
}

func scopedRead(query string, scope domain.Scope, threadColumn string, args ...any) (string, []any) {
	if scope.ThreadID != "" && threadColumn != "" {
		query += " AND " + threadColumn + " = ?"
		args = append(args, scope.ThreadID)
	}
	return query, args
}

func optionalFilter(query, column string, id domain.ID, args []any) (string, []any) {
	if id != "" {
		return query + " AND " + column + " = ?", append(args, id)
	}
	return query, args
}
