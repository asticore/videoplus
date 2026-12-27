package books

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// KOReader's "Progress sync" plugin can use this server. The custom server
// address is <Video Plus>/api/books/koreader. The user name is the Video Plus
// one. The password is made on the Books devices page, because KOReader sends
// an unsalted MD5 of it, which must not be the account password.

const koBase = "koreader/"

type koProgress struct {
	Document   string  `json:"document"`
	Progress   string  `json:"progress"`
	Percentage float64 `json:"percentage"`
	Device     string  `json:"device"`
	DeviceID   string  `json:"device_id"`
	Timestamp  int64   `json:"timestamp,omitempty"`
}

func (s *service) koreaderRoutes() []httpx.Route {
	r := func(method, p, summary string, h func(http.ResponseWriter, *http.Request) error) httpx.Route {
		return httpx.Route{Method: method, Path: "/api/books/" + koBase + p, Access: httpx.Public, Summary: summary, Handle: h}
	}
	return []httpx.Route{
		r("POST", "users/create", "KOReader: accounts are made in Video Plus", func(w http.ResponseWriter, _ *http.Request) error {
			return httpx.Forbidden("Use Login, not Register. Get the password in Video Plus under Books, then E-readers.")
		}),
		r("GET", "users/auth", "KOReader: check the sign-in", func(w http.ResponseWriter, r *http.Request) error {
			if _, err := s.koUser(r); err != nil {
				return err
			}
			return httpx.JSON(w, map[string]string{"authorized": "OK"})
		}),
		r("PUT", "syncs/progress", "KOReader: save a position", s.handleKOSave),
		r("GET", "syncs/progress/{document}", "KOReader: the saved position", s.handleKOLoad),
	}
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(key)))
	return hex.EncodeToString(sum[:])
}

// koUser checks the two headers KOReader sends.
func (s *service) koUser(r *http.Request) (int64, error) {
	var id int64
	var want string
	err := s.db.QueryRowContext(r.Context(), `SELECT u.id, d.ko_key FROM users u JOIN books_devices d ON d.user_id = u.id
		WHERE u.name = ? AND d.ko_key <> ''`, r.Header.Get("x-auth-user")).Scan(&id, &want)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	// The password is long and random, so it cannot be guessed by trying.
	if err != nil || subtle.ConstantTimeCompare([]byte(hashKey(r.Header.Get("x-auth-key"))), []byte(want)) != 1 {
		return 0, httpx.Unauthorized("Wrong user name or password.")
	}
	return id, nil
}

// match finds the book KOReader means, among those the user may see.
func (s *service) match(ctx context.Context, user int64, document string) (item int64, kind string, err error) {
	var u auth.User
	u, err = s.account(ctx, user)
	if err != nil {
		return 0, "", err
	}
	where, args := visible(u)
	list, err := s.books(ctx, `WHERE (m.ko_hash = ? OR m.ko_name = ?) AND `+where+` LIMIT 1`, append([]any{user, document, document}, args...)...)
	if err != nil || len(list) == 0 {
		return 0, "", err
	}
	return list[0].ID, list[0].Format, nil
}

// account reads enough of a user to filter libraries.
func (s *service) account(ctx context.Context, id int64) (auth.User, error) {
	u := auth.User{ID: id}
	if err := s.db.QueryRowContext(ctx, `SELECT role, all_libraries FROM users WHERE id = ?`, id).Scan(&u.Role, &u.AllLibraries); err != nil {
		return u, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT library_id FROM user_libraries WHERE user_id = ?`, id)
	if err != nil {
		return u, err
	}
	defer rows.Close()
	for rows.Next() {
		var lib int64
		if err := rows.Scan(&lib); err != nil {
			return u, err
		}
		u.Libraries = append(u.Libraries, lib)
	}
	return u, rows.Err()
}

var fragment = regexp.MustCompile(`DocFragment\[(\d+)\]`)

// fromKOReader turns a KOReader position into one the web readers understand.
// For an EPUB only the chapter is exact. For pages the number is.
func fromKOReader(format string, p koProgress) (Position, bool) {
	out := Position{Percent: max(0, min(p.Percentage, 1))}
	switch format {
	case "epub":
		m := fragment.FindStringSubmatch(p.Progress)
		if m == nil {
			return out, false
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 1 {
			return out, false
		}
		out.Part = n - 1
	case "pdf", "comic":
		n, err := strconv.Atoi(p.Progress)
		if err != nil || n < 1 {
			return out, false
		}
		out.Part = n - 1
	default:
		return out, false
	}
	return out, true
}

// toKOReader keeps the KOReader record in step with what was read on the web.
func (s *service) toKOReader(ctx context.Context, user, item int64, format string, p Position) error {
	var progress string
	switch format {
	case "epub":
		progress = "/body/DocFragment[" + strconv.Itoa(p.Part+1) + "]/body"
	case "pdf", "comic":
		progress = strconv.Itoa(p.Part + 1)
	default:
		return nil
	}
	var hash, name string
	err := s.db.QueryRowContext(ctx, `SELECT ko_hash, ko_name FROM books_meta WHERE item_id = ?`, item).Scan(&hash, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// KOReader names a file by its content or by its file name, as the reader chose.
	for _, doc := range []string{hash, name} {
		if doc == "" {
			continue
		}
		if err := s.keepKO(ctx, user, koProgress{Document: doc, Progress: progress, Percentage: p.Percent, Device: "Video Plus", DeviceID: "videoplus-web"}); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) keepKO(ctx context.Context, user int64, p koProgress) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO books_koreader (user_id, document, progress, percentage, device, device_id, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET progress = excluded.progress, percentage = excluded.percentage, device = excluded.device, device_id = excluded.device_id, updated_at = excluded.updated_at`,
		user, p.Document, p.Progress, p.Percentage, p.Device, p.DeviceID, db.Now()/1000)
	return err
}

func (s *service) handleKOSave(w http.ResponseWriter, r *http.Request) error {
	user, err := s.koUser(r)
	if err != nil {
		return err
	}
	// Not httpx.Body: a newer KOReader may send fields this server does not know.
	var in koProgress
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil || in.Document == "" || in.Progress == "" {
		return httpx.BadRequest("Send a document and its progress.")
	}
	ctx := r.Context()
	if err := s.keepKO(ctx, user, in); err != nil {
		return err
	}
	item, format, err := s.match(ctx, user, in.Document)
	if err != nil {
		return err
	}
	if p, ok := fromKOReader(format, in); item != 0 && ok {
		if err := s.save(ctx, user, item, p); err != nil {
			return err
		}
	}
	return httpx.JSON(w, map[string]any{"document": in.Document, "timestamp": db.Now() / 1000})
}

func (s *service) handleKOLoad(w http.ResponseWriter, r *http.Request) error {
	user, err := s.koUser(r)
	if err != nil {
		return err
	}
	var p koProgress
	err = s.db.QueryRowContext(r.Context(), `SELECT document, progress, percentage, device, device_id, updated_at FROM books_koreader
		WHERE user_id = ? AND document = ?`, user, r.PathValue("document")).Scan(&p.Document, &p.Progress, &p.Percentage, &p.Device, &p.DeviceID, &p.Timestamp)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.JSON(w, struct{}{})
	}
	if err != nil {
		return err
	}
	return httpx.JSON(w, p)
}
