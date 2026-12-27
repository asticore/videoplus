package arr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// secretMask stands in for a stored secret when it is shown. Sending it back
// keeps the stored one.
const secretMask = "••••••••"

// secrets visits every string field tagged secret:"1", in v and in structs it holds.
func secrets(v reflect.Value, visit func(path string, f reflect.Value)) { walkSecrets(v, "", visit) }

func walkSecrets(v reflect.Value, at string, visit func(string, reflect.Value)) {
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	for i := range v.NumField() {
		f, path := v.Field(i), at+"."+v.Type().Field(i).Name
		switch {
		case f.Kind() == reflect.Struct:
			walkSecrets(f, path, visit)
		case f.Kind() == reflect.String && v.Type().Field(i).Tag.Get("secret") != "":
			visit(path, f)
		}
	}
}

// mask hides the secrets in v, which must be a pointer to a struct.
func mask(v any) {
	secrets(reflect.ValueOf(v), func(_ string, f reflect.Value) {
		if f.String() != "" {
			f.SetString(secretMask)
		}
	})
}

// unmask puts back the secrets of old where v holds the mask.
func unmask(v, old any) {
	was := map[string]string{}
	secrets(reflect.ValueOf(old), func(p string, f reflect.Value) { was[p] = f.String() })
	secrets(reflect.ValueOf(v), func(p string, f reflect.Value) {
		if f.String() == secretMask {
			f.SetString(was[p])
		}
	})
}

// document is one kind of JSON document in arr_config.
type document[T any] struct {
	kind string
	id   func(*T) *int64
	// check fixes small mistakes and refuses the rest. It may be nil.
	check func(ctx context.Context, s *Service, v *T) error
	// used refuses to delete a document something still needs. It may be nil.
	used func(ctx context.Context, s *Service, id int64) error
}

func (d document[T]) list(ctx context.Context, q db.Querier) ([]T, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, data FROM arr_config WHERE type = ? ORDER BY id`, d.kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		v, err := d.decode(id, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (d document[T]) decode(id int64, raw string) (T, error) {
	var v T
	err := json.Unmarshal([]byte(raw), &v)
	*d.id(&v) = id
	noNulls(&v)
	return v, err
}

// noNulls makes the missing lists and maps of a struct empty ones, so that the
// web app never meets null. v is a pointer to it.
func noNulls(v any) {
	e := reflect.ValueOf(v).Elem()
	for i := range e.NumField() {
		switch f := e.Field(i); {
		case !f.CanSet():
		case f.Kind() == reflect.Slice && f.IsNil():
			f.Set(reflect.MakeSlice(f.Type(), 0, 0))
		case f.Kind() == reflect.Map && f.IsNil():
			f.Set(reflect.MakeMap(f.Type()))
		}
	}
}

func (d document[T]) get(ctx context.Context, q db.Querier, id int64) (T, error) {
	var raw string
	if err := q.QueryRowContext(ctx, `SELECT data FROM arr_config WHERE id = ? AND type = ?`, id, d.kind).Scan(&raw); err != nil {
		var none T
		return none, err
	}
	return d.decode(id, raw)
}

func (d document[T]) save(ctx context.Context, q db.Querier, v *T) error {
	noNulls(v)
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	id := d.id(v)
	if *id != 0 {
		_, err = q.ExecContext(ctx, `UPDATE arr_config SET data = ? WHERE id = ? AND type = ?`, string(raw), *id, d.kind)
		return err
	}
	return q.QueryRowContext(ctx, `INSERT INTO arr_config (type, data) VALUES (?, ?) RETURNING id`, d.kind, string(raw)).Scan(id)
}

func (d document[T]) remove(ctx context.Context, q db.Querier, id int64) error {
	_, err := q.ExecContext(ctx, `DELETE FROM arr_config WHERE id = ? AND type = ?`, id, d.kind)
	return err
}

func missing(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("That %s was not found.", what)
	}
	return err
}

func toJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err) // only plain structs and lists are passed in
	}
	return string(raw)
}

// sentence turns an error into text for people.
func sentence(err error) string {
	s := strings.TrimSpace(err.Error())
	if s == "" {
		return "Something went wrong."
	}
	r := []rune(s)
	s = strings.ToUpper(string(r[:1])) + string(r[1:])
	if !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return s
}

func sentenceText(s string) string { return sentence(errors.New(s)) }
