// Package sharing makes invite links for new accounts and share links that play
// one title without an account.
package sharing

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module lets people in by link.
var Module = module.Module{
	ID:          "sharing",
	Name:        "Invites and share links",
	Description: "Invite people with a link, or share one title with someone who has no account.",
	Default:     true,
	Migrations:  sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		s := &service{Deps: d, secret: make([]byte, 32)}
		rand.Read(s.secret)
		return module.Parts{Routes: s.routes()}, nil
	},
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

type service struct {
	module.Deps
	secret []byte // signs stream addresses until the next restart
}

const (
	day     = 24 * time.Hour
	maxDays = 365
	// keyLife is how long an opened share can be played before asking again.
	keyLife = 12 * time.Hour
)

type InviteInput struct {
	Role         auth.Role `json:"role"`
	AllLibraries bool      `json:"allLibraries"`
	Libraries    []int64   `json:"libraries"`
	Uses         int       `json:"uses"`
	Days         int       `json:"days"`
}

type Invite struct {
	ID        int64     `json:"id"`
	Token     string    `json:"token"`
	Role      auth.Role `json:"role"`
	UsesLeft  int       `json:"usesLeft"`
	ExpiresAt int64     `json:"expiresAt"`
}

type Join struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

type LinkInput struct {
	ItemID   int64  `json:"itemId"`
	Password string `json:"password"` // optional
	Days     int    `json:"days"`
}

type Link struct {
	ID        int64  `json:"id"`
	Token     string `json:"token"`
	ItemID    int64  `json:"itemId"`
	Title     string `json:"title"`
	By        string `json:"by"`
	Locked    bool   `json:"locked"`
	ExpiresAt int64  `json:"expiresAt"`
}

type Unlock struct {
	Password string `json:"password"`
}

// Shared is what a visitor with the link gets.
type Shared struct {
	Title    string       `json:"title"`
	Overview string       `json:"overview"`
	Files    []SharedFile `json:"files"`
}

type SharedFile struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/sharing/invites", Access: httpx.Admin, Summary: "Invite links that still work", Resp: []Invite{}, Handle: s.handleInvites},
		{Method: "POST", Path: "/api/sharing/invites", Access: httpx.Admin, Summary: "Make an invite link", Req: InviteInput{}, Resp: Invite{}, Handle: s.handleNewInvite},
		{Method: "DELETE", Path: "/api/sharing/invites/{id}", Access: httpx.Admin, Summary: "Cancel an invite link", Handle: s.handleDeleteInvite},
		{Method: "GET", Path: "/api/sharing/join/{token}", Summary: "Whether an invite link still works", Handle: s.handleCheckInvite},
		{Method: "POST", Path: "/api/sharing/join/{token}", Summary: "Make an account from an invite link", Req: Join{}, Handle: s.handleJoin},
		{Method: "GET", Path: "/api/sharing/links", Access: httpx.User, Summary: "Your share links. Admins see everyone's", Resp: []Link{}, Handle: s.handleLinks},
		{Method: "POST", Path: "/api/sharing/links", Access: httpx.User, Summary: "Share one title by link", Req: LinkInput{}, Resp: Link{}, Handle: s.handleNewLink},
		{Method: "DELETE", Path: "/api/sharing/links/{id}", Access: httpx.User, Summary: "Stop sharing", Handle: s.handleDeleteLink},
		{Method: "POST", Path: "/api/sharing/open/{token}", Summary: "Open a share link, with its password if it has one", Req: Unlock{}, Resp: Shared{}, Handle: s.handleOpen},
		{Method: "GET", Path: "/api/sharing/stream/{token}/{file}", Summary: "A shared file. Query: expires, key", Handle: s.handleStream},
	}
}

func newToken() string {
	b := make([]byte, 18)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func expiry(days int) (int64, error) {
	if days < 1 || days > maxDays {
		return 0, httpx.BadRequest("Choose between 1 and %d days.", maxDays)
	}
	return db.Now() + (time.Duration(days) * day).Milliseconds(), nil
}

func (s *service) handleInvites(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.DB.QueryContext(r.Context(), `SELECT id, token, role, uses_left, expires_at FROM sharing_invites
		WHERE uses_left > 0 AND expires_at > ? ORDER BY id DESC`, db.Now())
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Invite{}
	for rows.Next() {
		var i Invite
		if err := rows.Scan(&i.ID, &i.Token, &i.Role, &i.UsesLeft, &i.ExpiresAt); err != nil {
			return err
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleNewInvite(w http.ResponseWriter, r *http.Request) error {
	var in InviteInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	// An admin account is never handed out by link.
	if in.Role != auth.RoleMember && in.Role != auth.RoleChild && in.Role != auth.RoleGuest {
		return httpx.BadRequest("Choose member, child or guest.")
	}
	if in.Uses < 1 || in.Uses > 100 {
		return httpx.BadRequest("An invite can be used 1 to 100 times.")
	}
	expires, err := expiry(in.Days)
	if err != nil {
		return err
	}
	libs, err := json.Marshal(in.Libraries)
	if err != nil {
		return err
	}
	out := Invite{Token: newToken(), Role: in.Role, UsesLeft: in.Uses, ExpiresAt: expires}
	err = s.DB.QueryRowContext(r.Context(), `INSERT INTO sharing_invites (token, role, all_libraries, libraries, uses_left, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`, out.Token, in.Role, in.AllLibraries, string(libs), in.Uses, expires, db.Now()).Scan(&out.ID)
	if err != nil {
		return err
	}
	s.Auth.Audit(r, auth.From(r.Context()).Name, "Made an invite link", string(in.Role))
	return httpx.Created(w, out)
}

func (s *service) handleDeleteInvite(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM sharing_invites WHERE id = ?`, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

const gone = "This link has expired or was cancelled."

func (s *service) handleCheckInvite(w http.ResponseWriter, r *http.Request) error {
	var n int
	err := s.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM sharing_invites WHERE token = ? AND uses_left > 0 AND expires_at > ?`,
		r.PathValue("token"), db.Now()).Scan(&n)
	if err != nil {
		return err
	}
	if n == 0 {
		return httpx.NotFound(gone)
	}
	return httpx.NoContent(w)
}

func (s *service) handleJoin(w http.ResponseWriter, r *http.Request) error {
	var in Join
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, token := r.Context(), r.PathValue("token")
	// Limits how often taken names can be tried.
	key := "join:" + auth.ClientIP(r)
	if s.Auth.Blocked(key) {
		return httpx.TooMany("Too many attempts. Wait 15 minutes and try again.")
	}
	if in.Email == "" {
		return httpx.BadRequest("Enter your email address. It is what you sign in with.")
	}
	// The use is taken first, so two people cannot share the last one.
	user := auth.UserInput{Name: in.Name, Email: in.Email, Password: in.Password}
	var libs string
	err := s.DB.QueryRowContext(ctx, `UPDATE sharing_invites SET uses_left = uses_left - 1 WHERE token = ? AND uses_left > 0 AND expires_at > ?
		RETURNING role, all_libraries, libraries`, token, db.Now()).Scan(&user.Role, &user.AllLibraries, &libs)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound(gone)
	}
	if err != nil {
		return err
	}
	var made auth.User
	err = json.Unmarshal([]byte(libs), &user.Libraries)
	if err == nil {
		made, err = s.Auth.Create(ctx, user)
	}
	if err != nil {
		s.Auth.Failed(key)
		if _, undo := s.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE sharing_invites SET uses_left = uses_left + 1 WHERE token = ?`, token); undo != nil {
			s.Log.Error("could not give an invite its use back", "error", undo)
		}
		return err
	}
	s.Auth.Audit(r, made.Name, "Joined by invite link", "")
	if err := s.Auth.Invite(r, made.ID, "Welcome to "+auth.ServerName()+".", true); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleLinks(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	rows, err := s.DB.QueryContext(r.Context(), `SELECT l.id, l.token, l.item_id, i.title, u.name, l.password <> '', l.expires_at
		FROM sharing_links l JOIN items i ON i.id = l.item_id JOIN users u ON u.id = l.user_id
		WHERE l.expires_at > ? AND (l.user_id = ? OR ?) ORDER BY l.id DESC`, db.Now(), u.ID, u.Admin())
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Link{}
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.ID, &l.Token, &l.ItemID, &l.Title, &l.By, &l.Locked, &l.ExpiresAt); err != nil {
			return err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// canShare is checked again each time a link is opened.
func canShare(u auth.User) bool {
	return (u.Admin() || u.Role == auth.RoleMember) && !u.Limits.NoDownloads && u.Limits.DownloadGB == 0 && u.Limits.MaxHeight == 0 && !u.Blocked("sharing")
}

func (s *service) handleNewLink(w http.ResponseWriter, r *http.Request) error {
	var in LinkInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if !canShare(u) {
		return httpx.Forbidden("Your account cannot make share links.")
	}
	item, err := s.Library.Item(ctx, u, in.ItemID)
	if err != nil {
		return err
	}
	if !item.Playable {
		return httpx.BadRequest("Share one movie, episode or song at a time.")
	}
	expires, err := expiry(in.Days)
	if err != nil {
		return err
	}
	hash := ""
	if in.Password != "" {
		if len(in.Password) > 1024 {
			return httpx.BadRequest("That password is too long.")
		}
		if hash, err = s.Auth.HashPassword(ctx, in.Password); err != nil {
			return err
		}
	}
	out := Link{Token: newToken(), ItemID: item.ID, Title: item.Title, By: u.Name, Locked: hash != "", ExpiresAt: expires}
	err = s.DB.QueryRowContext(ctx, `INSERT INTO sharing_links (token, user_id, item_id, password, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?) RETURNING id`,
		out.Token, u.ID, item.ID, hash, expires, db.Now()).Scan(&out.ID)
	if err != nil {
		return err
	}
	s.Auth.Audit(r, u.Name, "Made a share link", item.Title)
	return httpx.Created(w, out)
}

func (s *service) handleDeleteLink(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	u := auth.From(r.Context())
	res, err := s.DB.ExecContext(r.Context(), `DELETE FROM sharing_links WHERE id = ? AND (user_id = ? OR ?)`, id, u.ID, u.Admin())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.NotFound("That was not found.")
	}
	return httpx.NoContent(w)
}

// link finds a live share and the person who made it, as they are now.
func (s *service) link(ctx context.Context, token string) (u auth.User, item int64, password string, err error) {
	var owner int64
	err = s.DB.QueryRowContext(ctx, `SELECT user_id, item_id, password FROM sharing_links WHERE token = ? AND expires_at > ?`, token, db.Now()).Scan(&owner, &item, &password)
	if err == nil {
		u, err = auth.Load(ctx, s.DB, owner)
	}
	if errors.Is(err, sql.ErrNoRows) || err == nil && !canShare(u) {
		err = httpx.NotFound(gone)
	}
	return
}

// sign ties a stream address to one share, one password and a time limit.
func (s *service) sign(token, password string, expires int64) string {
	h := hmac.New(sha256.New, s.secret)
	h.Write([]byte(token + "\n" + password + "\n" + strconv.FormatInt(expires, 10)))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (s *service) handleOpen(w http.ResponseWriter, r *http.Request) error {
	var in Unlock
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, token := r.Context(), r.PathValue("token")
	u, itemID, hash, err := s.link(ctx, token)
	if err != nil {
		return err
	}
	if hash != "" {
		if in.Password == "" {
			return &httpx.Error{Status: http.StatusUnauthorized, Code: "password_required", Message: "This link has a password."}
		}
		key := "share:" + auth.ClientIP(r)
		if s.Auth.Blocked(key) {
			return httpx.TooMany("Too many attempts. Wait 15 minutes and try again.")
		}
		ok, err := s.Auth.CheckPassword(ctx, hash, in.Password)
		if err != nil {
			return err
		}
		if !ok {
			s.Auth.Failed(key)
			return &httpx.Error{Status: http.StatusUnauthorized, Code: "password_required", Message: "That password is not right."}
		}
	}
	item, err := s.Library.Item(ctx, u, itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound(gone)
	}
	if err != nil {
		return err
	}
	files, err := s.Library.Files(ctx, u, itemID)
	if err != nil {
		return err
	}
	out := Shared{Title: item.Title, Overview: item.Overview, Files: []SharedFile{}}
	if item.ParentTitle != "" {
		out.Title = item.ParentTitle + ": " + item.Title
	}
	expires := db.Now() + keyLife.Milliseconds()
	for _, f := range files {
		out.Files = append(out.Files, SharedFile{Name: f.Name,
			URL: "/api/sharing/stream/" + token + "/" + strconv.FormatInt(f.ID, 10) + "?expires=" + strconv.FormatInt(expires, 10) + "&key=" + s.sign(token, hash, expires)})
	}
	return httpx.JSON(w, out)
}

func (s *service) handleStream(w http.ResponseWriter, r *http.Request) error {
	ctx, token := r.Context(), r.PathValue("token")
	u, itemID, hash, err := s.link(ctx, token)
	if err != nil {
		return err
	}
	expires, _ := strconv.ParseInt(r.URL.Query().Get("expires"), 10, 64)
	if expires < db.Now() || !hmac.Equal([]byte(r.URL.Query().Get("key")), []byte(s.sign(token, hash, expires))) {
		return httpx.Unauthorized("Open the share link again.")
	}
	files, err := s.Library.Files(ctx, u, itemID)
	if err != nil {
		return err
	}
	for _, f := range files {
		if strconv.FormatInt(f.ID, 10) != r.PathValue("file") {
			continue
		}
		node, err := s.Nodes.Get(f.Location.Node)
		if err != nil {
			return httpx.Unavailable("The computer that holds this file is offline.")
		}
		body, info, err := node.Open(ctx, f.Location.Root, f.Location.Rel)
		if err != nil {
			return httpx.Unavailable("That file cannot be read right now.")
		}
		defer body.Close()
		// Only video and audio are shown in the page. Anything else is saved.
		ct := mime.TypeByExtension(strings.ToLower(path.Ext(f.Name)))
		if !strings.HasPrefix(ct, "video/") && !strings.HasPrefix(ct, "audio/") {
			ct = "application/octet-stream"
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "private, no-cache")
		http.ServeContent(w, r, "", time.UnixMilli(info.Modified), body)
		return nil
	}
	return httpx.NotFound(gone)
}
