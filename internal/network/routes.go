package network

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

const (
	kindAccess = "access"
	kindLink   = "link"
)

// Pass is the access file, or the link file, that an owner hands out. It holds no
// password, works once and runs out.
type Pass struct {
	Videoplus string `json:"videoplus"` // access or link
	Server    Signed `json:"server"`
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expiresAt"`
}

type PassInput struct {
	Role         auth.Role `json:"role"`
	AllLibraries bool      `json:"allLibraries"`
	Libraries    []int64   `json:"libraries"`
	Days         int       `json:"days"`
}

// Redeem is how another server uses a file.
type Redeem struct {
	Code    string `json:"code"`
	Profile Signed `json:"profile"`
	Record  Signed `json:"record"` // of the server that sends it
}

type Start struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Device   string `json:"device"`
}

type UsePass struct {
	Pass     Pass   `json:"pass"`
	Password string `json:"password"`
}

type Change struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// Account is what a person sees about their account across servers.
type Account struct {
	ServerID string `json:"serverId"`
	Shared   bool   `json:"shared"` // it can travel to other servers
	Servers  []Link `json:"servers"`
	Offered  []Pass `json:"offered"`
}

type Servers struct {
	ServerID string `json:"serverId"`
	Servers  []Seen `json:"servers"`
}

// Seen is a server and its addresses, newest first known.
type Seen struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	URLs []string `json:"urls"`
	Seq  int64    `json:"seq"`
}

type RestoreCode struct {
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expiresAt"`
}

type RestoreInput struct {
	Code   string `json:"code"`
	Device string `json:"device"`
}

type Restored struct {
	Token string    `json:"token"`
	User  auth.User `json:"user"`
	Servers
}

type restore struct {
	user  int64
	until time.Time
}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/network/servers", Access: httpx.User, Summary: "Your servers and their newest addresses", Resp: Servers{}, Handle: s.handleServers},
		{Method: "GET", Path: "/api/network/account", Access: httpx.User, Summary: "Your account across servers", Resp: Account{}, Handle: s.handleAccount},
		{Method: "POST", Path: "/api/network/account/add", Access: httpx.User, Summary: "Add your account to another server with its access file", Req: UsePass{}, Handle: s.handleAdd},
		{Method: "POST", Path: "/api/network/account/name", Access: httpx.User, Summary: "Change your name on every server", Req: Change{}, Handle: s.handleRename},
		{Method: "POST", Path: "/api/network/account/delete", Access: httpx.User, Summary: "Delete your account on every server", Req: Change{}, Handle: s.handleDelete},
		{Method: "POST", Path: "/api/network/sync", Access: httpx.User, Summary: "Fetch history and changes from your other servers now", Handle: s.handleSyncNow},

		{Method: "POST", Path: "/api/network/restore", Access: httpx.User, Summary: "Make a code that signs a new device in as you", Resp: RestoreCode{}, Handle: s.handleRestoreCode},
		{Method: "POST", Path: "/api/network/restore/redeem", Summary: "Sign a new device in with a restore code", Req: RestoreInput{}, Resp: Restored{}, Handle: s.handleRedeem},

		{Method: "POST", Path: "/api/network/passes", Access: httpx.Admin, Summary: "Make an access file for one person", Req: PassInput{}, Resp: Pass{}, Handle: s.handleNewPass},
		{Method: "POST", Path: "/api/network/start", Summary: "Make an account with an access file", Req: Start{}, Resp: auth.Login{}, Handle: s.handleStart},
		{Method: "POST", Path: "/api/network/join", Summary: "An account from another server arrives with an access file", Req: Redeem{}, Resp: Signed{}, Handle: s.handleJoin},

		{Method: "GET", Path: "/api/network/links", Access: httpx.Admin, Summary: "Linked servers", Resp: []Link{}, Handle: s.handleLinks},
		{Method: "POST", Path: "/api/network/links/file", Access: httpx.Admin, Summary: "Make a file that lets another server link to this one", Resp: Pass{}, Handle: s.handleLinkFile},
		{Method: "POST", Path: "/api/network/links", Access: httpx.Admin, Summary: "Link to a server with its link file", Req: Pass{}, Handle: s.handleAddLink},
		{Method: "DELETE", Path: "/api/network/links/{id}", Access: httpx.Admin, Summary: "Stop working with a server", Handle: s.handleRemoveLink},
		{Method: "GET", Path: "/api/network/links/{id}/people", Access: httpx.Admin, Summary: "People on a linked server", Resp: []Person{}, Handle: s.handleLinkPeople},
		{Method: "POST", Path: "/api/network/links/{id}/offers", Access: httpx.Admin, Summary: "Offer someone there access to libraries here", Req: Offer{}, Handle: s.handleSendOffer},

		{Method: "GET", Path: "/api/network/links/{id}/share", Access: httpx.Admin, Summary: "What a linked server may copy from here, and what it copied", Resp: Share{}, Handle: s.handleShare},
		{Method: "PUT", Path: "/api/network/links/{id}/share", Access: httpx.Admin, Summary: "Choose what a linked server may copy from here. No libraries means nothing", Req: ShareInput{}, Handle: s.handleSaveShare},
		{Method: "GET", Path: "/api/network/links/{id}/titles", Access: httpx.User, Summary: "Titles a linked server lets this one copy. Query: search, parent, offset, route", Resp: Titles{}, Handle: s.handleTitles},
		{Method: "GET", Path: "/api/network/reach", Access: httpx.User, Summary: "Servers that linked ones pass copies on from", Resp: []Reach{}, Handle: s.handleReach},
		{Method: "GET", Path: "/api/network/copies", Access: httpx.User, Summary: "Copies from linked servers. Admins see everyone's", Resp: Copies{}, Handle: s.handleCopies},
		{Method: "POST", Path: "/api/network/copies", Access: httpx.User, Summary: "Copy a title from a linked server. An admin may have to allow it", Req: CopyInput{}, Handle: s.handleCopy},
		{Method: "PUT", Path: "/api/network/copies/settings", Access: httpx.Admin, Summary: "Choose whether members may copy without asking", Req: CopySettings{}, Handle: s.handleCopySettings},
		{Method: "POST", Path: "/api/network/copies/{id}/start", Access: httpx.Admin, Summary: "Allow a copy, or try it again", Handle: s.handleStartCopy},
		{Method: "DELETE", Path: "/api/network/copies/{id}", Access: httpx.User, Summary: "Refuse, cancel or clear a copy. Finished files stay", Handle: s.handleDropCopy},

		{Method: "POST", Path: "/api/network/peer/titles", Summary: "Titles a linked server may copy", Req: Envelope{}, Handle: s.handlePeerTitles},
		{Method: "POST", Path: "/api/network/peer/files", Summary: "The files of a title, for a linked server", Req: Envelope{}, Handle: s.handlePeerFiles},
		{Method: "POST", Path: "/api/network/peer/file", Summary: "One file, for a linked server", Req: Envelope{}, Handle: s.handlePeerFile},
		{Method: "POST", Path: "/api/network/peer/routes", Summary: "Servers that this one passes copies on from", Req: Envelope{}, Handle: s.handlePeerRoutes},
		{Method: "POST", Path: "/api/network/peer/passed/routes", Summary: "The same, asked through another server", Req: Envelope{}, Handle: s.handlePeerRoutes},
		{Method: "POST", Path: "/api/network/peer/passed/titles", Summary: "Titles, asked through another server", Req: Envelope{}, Handle: s.handlePeerTitles},
		{Method: "POST", Path: "/api/network/peer/passed/files", Summary: "The files of a title, asked through another server", Req: Envelope{}, Handle: s.handlePeerFiles},
		{Method: "POST", Path: "/api/network/peer/passed/file", Summary: "One file, asked through another server", Req: Envelope{}, Handle: s.handlePeerFile},
		{Method: "POST", Path: "/api/network/peer/link", Summary: "Another server uses a link file", Req: Redeem{}, Resp: Signed{}, Handle: s.handlePeerLink},
		{Method: "POST", Path: "/api/network/peer/profile", Summary: "A change that an account signed", Req: Signed{}, Handle: s.handlePushProfile},
		{Method: "POST", Path: "/api/network/peer/record", Summary: "A known server's new address", Req: Signed{}, Handle: s.handlePushRecord},
		{Method: "POST", Path: "/api/network/peer/sync", Summary: "Account changes and history between a person's servers", Req: Envelope{}, Handle: s.handleSync},
		{Method: "POST", Path: "/api/network/peer/people", Summary: "Names, for a linked server", Req: Envelope{}, Handle: s.handlePeople},
		{Method: "POST", Path: "/api/network/peer/offer", Summary: "Access offered by a linked server", Req: Envelope{}, Handle: s.handleOffer},
	}
}

// seenURL is the address the person is using now.
func seenURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// servers is this server and the others on the person's account.
func (s *service) servers(r *http.Request, user int64) (Servers, error) {
	ctx := r.Context()
	mine, _, err := s.record(ctx, seenURL(r))
	if err != nil {
		return Servers{}, err
	}
	me, err := server(mine)
	if err != nil {
		return Servers{}, err
	}
	out := Servers{ServerID: me.ID, Servers: []Seen{{me.ID, me.Name, me.URLs, me.Seq}}}
	p, _, err := s.profileOf(ctx, user)
	if noRows(err) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	for _, m := range p.Servers {
		v, err := server(m)
		if err != nil || v.ID == me.ID {
			continue
		}
		if newer, _, err := s.known(ctx, v.ID); err == nil && newer.Seq > v.Seq {
			v = newer
		}
		out.Servers = append(out.Servers, Seen{v.ID, v.Name, v.URLs, v.Seq})
	}
	return out, nil
}

func (s *service) handleServers(w http.ResponseWriter, r *http.Request) error {
	out, err := s.servers(r, auth.From(r.Context()).ID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleAccount(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	list, err := s.servers(r, u.ID)
	if err != nil {
		return err
	}
	out := Account{ServerID: list.ServerID, Servers: []Link{}, Offered: []Pass{}}
	for _, v := range list.Servers[1:] {
		out.Servers = append(out.Servers, Link{v.ID, v.Name, v.URLs})
	}
	if _, _, err := s.profileOf(ctx, u.ID); err == nil {
		out.Shared = true
	} else if !noRows(err) {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT pass FROM network_offers WHERE user_id = ?`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var p Pass
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if json.Unmarshal([]byte(raw), &p) == nil && p.ExpiresAt > db.Now() {
			out.Offered = append(out.Offered, p)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// person refuses API keys: they must not change the account itself.
func person(r *http.Request) (auth.User, error) {
	u := auth.From(r.Context())
	if u.SessionID() == 0 {
		return u, httpx.Forbidden("Sign in with your own account to do that.")
	}
	return u, nil
}

func (s *service) handleAdd(w http.ResponseWriter, r *http.Request) error {
	var in UsePass
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	u, err := grownUp(r)
	if err != nil {
		return err
	}
	to, err := server(in.Pass.Server)
	if err != nil || in.Pass.Videoplus != kindAccess {
		return httpx.BadRequest("That is not an access file.")
	}
	mine, _, err := s.record(ctx, seenURL(r))
	if err != nil {
		return err
	}
	me, err := server(mine)
	if err != nil {
		return err
	}
	if me.ID == to.ID {
		return httpx.BadRequest("That file is for this server. Use it on the server where you have your account.")
	}
	p, key, err := s.unlock(ctx, u, in.Password)
	if err != nil {
		return err
	}
	// The list keeps this server and adds or refreshes the other one.
	p.Servers = replace(replace(p.Servers, me.ID, mine), to.ID, in.Pass.Server)
	p.Seq++
	m := sign(key, "profile", p)
	var theirs Signed
	if err := s.call(ctx, to, "join", Redeem{Code: in.Pass.Code, Profile: m, Record: mine}, &theirs); err != nil {
		return err
	}
	if v, err := server(theirs); err != nil || v.ID != to.ID {
		return httpx.BadRequest("%s answered as a different server.", to.Name)
	}
	if _, err := s.remember(ctx, theirs, false); err != nil {
		return err
	}
	defer func() {
		// The new server gets what was watched here before, once the account is saved.
		if err := s.queueAll(context.WithoutCancel(ctx), u.ID, to.ID); err != nil {
			s.Log.Error("could not queue history for the new server", "error", err)
		}
		s.played()
	}()
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM network_offers WHERE user_id = ? AND server_id = ?`, u.ID, to.ID); err != nil {
		return err
	}
	if err := s.publish(ctx, u.ID, p, key); err != nil {
		return err
	}
	s.Auth.Audit(r, u.Name, "Added their account to another server", to.Name)
	s.Auth.Notify(ctx, u.ID, "Your account was added to a server", fmt.Sprintf("Your account on %s was added to %.100s. If this was not you, change your password now.", auth.ServerName(), to.Name))
	return httpx.NoContent(w)
}

func replace(list []Signed, id string, m Signed) []Signed {
	out := []Signed{m}
	for _, old := range list {
		if v, err := server(old); err == nil && v.ID != id {
			out = append(out, old)
		}
	}
	return out
}

// grownUp refuses child accounts changes that reach other servers.
func grownUp(r *http.Request) (auth.User, error) {
	u, err := person(r)
	if err == nil && u.Role == auth.RoleChild {
		err = httpx.Forbidden("Ask the server's owner to do that for a child account.")
	}
	return u, err
}

func (s *service) handleRename(w http.ResponseWriter, r *http.Request) error {
	var in Change
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u, err := grownUp(r)
	if err != nil {
		return err
	}
	in.Name = strings.TrimSpace(in.Name)
	if n := len([]rune(in.Name)); n < 1 || n > 64 {
		return httpx.BadRequest("Enter a name of up to 64 characters.")
	}
	ctx := r.Context()
	var taken int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE name = ? AND id <> ?`, in.Name, u.ID).Scan(&taken); err != nil {
		return err
	}
	if taken > 0 {
		return httpx.Conflict("Someone already uses the name %s.", in.Name)
	}
	p, hash, key, err := s.check(r, u, in.Password)
	if err != nil {
		return err
	}
	if err := s.Auth.SyncAccount(ctx, u.ID, in.Name, "", hash); err != nil {
		return err
	}
	if key != nil {
		p.Name = in.Name
		if err := s.publish(ctx, u.ID, p, key); err != nil {
			return err
		}
	}
	s.Auth.Audit(r, u.Name, "Changed their name", in.Name)
	return httpx.NoContent(w)
}

func (s *service) handleDelete(w http.ResponseWriter, r *http.Request) error {
	var in Change
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u, err := grownUp(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, _, key, err := s.check(r, u, in.Password)
	if err != nil {
		return err
	}
	// The account goes first: it fails for the only admin, and then nothing else
	// must change.
	if err := s.Auth.Remove(ctx, u.ID); err != nil {
		return err
	}
	if key != nil {
		p.Deleted = true
		if err := s.publish(ctx, 0, p, key); err != nil {
			return err
		}
	}
	s.Auth.Audit(r, u.Name, "Deleted their account", "")
	return httpx.NoContent(w)
}

func (s *service) handleSyncNow(w http.ResponseWriter, r *http.Request) error {
	if err := s.pull(r.Context(), auth.From(r.Context()).ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleRestoreCode(w http.ResponseWriter, r *http.Request) error {
	u, err := person(r)
	if err != nil {
		return err
	}
	const letters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	b := make([]byte, 10)
	rand.Read(b)
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	until := time.Now().Add(10 * time.Minute)
	s.mu.Lock()
	defer s.mu.Unlock()
	// One code per account, so memory stays small.
	for k, v := range s.codes {
		if v.user == u.ID || time.Now().After(v.until) {
			delete(s.codes, k)
		}
	}
	s.codes[string(b)] = restore{u.ID, until}
	return httpx.JSON(w, RestoreCode{string(b), until.UnixMilli()})
}

func (s *service) handleRedeem(w http.ResponseWriter, r *http.Request) error {
	var in RestoreInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	key := "restore:" + auth.ClientIP(r)
	if s.Auth.Blocked(key) {
		return httpx.TooMany("Too many wrong codes. Wait 15 minutes and try again.")
	}
	code := strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(in.Code))
	s.mu.Lock()
	v, ok := s.codes[code]
	delete(s.codes, code)
	s.mu.Unlock()
	if !ok || time.Now().After(v.until) {
		s.Auth.Failed(key)
		return httpx.BadRequest("That code is not right, or it has expired.")
	}
	login, err := s.Auth.StartSession(w, r, v.user, in.Device)
	if err != nil {
		return err
	}
	list, err := s.servers(r, v.user)
	if err != nil {
		return err
	}
	return httpx.JSON(w, Restored{login.Token, login.User, list})
}

func (s *service) newPass(r *http.Request, kind string, in PassInput) (Pass, error) {
	var out Pass
	ctx := r.Context()
	if kind == kindAccess && in.Role != auth.RoleMember && in.Role != auth.RoleChild && in.Role != auth.RoleGuest {
		return out, httpx.BadRequest("Choose member, child or guest.")
	}
	if in.Days < 1 || in.Days > 90 {
		return out, httpx.BadRequest("Choose between 1 and 90 days.")
	}
	record, _, err := s.record(ctx, seenURL(r))
	if err != nil {
		return out, err
	}
	if v, err := server(record); err != nil || len(v.URLs) == 0 {
		return out, httpx.BadRequest("Open Video Plus by its network address or your domain, not localhost, so that the file can say where this server is.")
	}
	libs, err := json.Marshal(in.Libraries)
	if err != nil {
		return out, err
	}
	out = Pass{Videoplus: kind, Server: record, Code: rand.Text(), ExpiresAt: db.Now() + int64(in.Days)*24*time.Hour.Milliseconds()}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM network_passes WHERE expires_at <= ?`, db.Now()); err != nil {
		return out, err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO network_passes (code_hash, kind, role, all_libraries, libraries, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		hashCode(out.Code), kind, in.Role, in.AllLibraries, string(libs), out.ExpiresAt)
	return out, err
}

// spend takes a pass, which works once.
func (s *service) spend(r *http.Request, code, kind string) (PassInput, error) {
	var in PassInput
	key := "pass:" + auth.ClientIP(r)
	if s.Auth.Blocked(key) {
		return in, httpx.TooMany("Too many attempts. Wait 15 minutes and try again.")
	}
	var libs string
	err := s.DB.QueryRowContext(r.Context(), `DELETE FROM network_passes WHERE code_hash = ? AND kind = ? AND expires_at > ? RETURNING role, all_libraries, libraries`,
		hashCode(code), kind, db.Now()).Scan(&in.Role, &in.AllLibraries, &libs)
	if noRows(err) {
		s.Auth.Failed(key)
		return in, httpx.NotFound("That file was used already or has expired. Ask for a new one.")
	}
	if err != nil {
		return in, err
	}
	return in, json.Unmarshal([]byte(libs), &in.Libraries)
}

func (s *service) handleNewPass(w http.ResponseWriter, r *http.Request) error {
	var in PassInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	out, err := s.newPass(r, kindAccess, in)
	if err != nil {
		return err
	}
	s.Auth.Audit(r, auth.From(r.Context()).Name, "Made an access file", string(in.Role))
	return httpx.Created(w, out)
}

func (s *service) handleLinkFile(w http.ResponseWriter, r *http.Request) error {
	out, err := s.newPass(r, kindLink, PassInput{Days: 2})
	if err != nil {
		return err
	}
	return httpx.Created(w, out)
}

// handleStart makes an account for someone with an access file and no server.
func (s *service) handleStart(w http.ResponseWriter, r *http.Request) error {
	var in Start
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if len([]rune(in.Password)) < minShared {
		return httpx.BadRequest("Use a password of at least %d characters.", minShared)
	}
	if err := auth.ValidPassword(in.Password); err != nil {
		return err
	}
	in.Name = strings.TrimSpace(in.Name)
	if n := len([]rune(in.Name)); n < 1 || n > 64 {
		return httpx.BadRequest("Enter a name of up to 64 characters.")
	}
	ctx := r.Context()
	email, err := s.Auth.FreeEmail(ctx, in.Email)
	if err != nil {
		return err
	}
	hash, err := s.Auth.HashPassword(ctx, in.Password)
	if err != nil {
		return err
	}
	pass, err := s.spend(r, in.Code, kindAccess)
	if err != nil {
		return err
	}
	id, err := s.Auth.AddAccount(ctx, auth.UserInput{Name: in.Name, Email: email, Role: pass.Role, AllLibraries: pass.AllLibraries, Libraries: pass.Libraries}, hash)
	if err != nil {
		return err
	}
	login, err := s.Auth.StartSession(w, r, id, in.Device)
	if err != nil {
		return err
	}
	// The profile is made now, while the password is at hand.
	p, key, err := s.unlock(ctx, login.User, in.Password)
	if err != nil {
		return err
	}
	mine, _, err := s.record(ctx, seenURL(r))
	if err != nil {
		return err
	}
	p.Servers = []Signed{mine}
	if _, err := s.save(ctx, id, p, key); err != nil {
		return err
	}
	if err := s.Auth.Invite(r, id, "Your account on "+auth.ServerName()+" is ready.", false); err != nil {
		return err
	}
	return httpx.JSON(w, login)
}

// handleJoin is the other end of handleAdd.
func (s *service) handleJoin(w http.ResponseWriter, r *http.Request) error {
	var in Redeem
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	p, err := profile(in.Profile)
	if err != nil || p.Deleted {
		return httpx.BadRequest("That account is not valid.")
	}
	from, err := server(in.Record)
	if err != nil || !p.lists(from.ID) {
		return httpx.BadRequest("That account is not valid.")
	}
	pass, err := s.spend(r, in.Code, kindAccess)
	if err != nil {
		return err
	}
	user, err := s.admitAccount(ctx, p, in.Profile, pass)
	if err != nil {
		return err
	}
	if _, err := s.remember(ctx, in.Record, false); err != nil {
		return err
	}
	mine, _, err := s.record(ctx, seenURL(r))
	if err != nil {
		return err
	}
	s.Auth.Audit(r, p.Name, "Joined from another server", from.Name)
	added := fmt.Sprintf("Your account from %.100s was added to %s.", from.Name, auth.ServerName())
	var verified bool
	if err := s.DB.QueryRowContext(ctx, `SELECT email_verified FROM users WHERE id = ?`, user).Scan(&verified); err != nil {
		return err
	}
	if verified {
		s.Auth.Notify(ctx, user, "Your account was added to a server", added)
	} else if err := s.Auth.Invite(r, user, added, false); err != nil {
		return err
	}
	return httpx.JSON(w, mine)
}

// admitAccount creates or extends the account behind a profile that arrives.
func (s *service) admitAccount(ctx context.Context, p Profile, m Signed, pass PassInput) (int64, error) {
	s.write.Lock()
	defer s.write.Unlock()
	var user int64
	if err := s.DB.QueryRowContext(ctx, `SELECT coalesce(user_id, 0) FROM network_profiles WHERE id = ?`, p.ID).Scan(&user); err != nil && !noRows(err) {
		return 0, err
	}
	old, kept, err := s.read(ctx, `SELECT doc FROM network_profiles WHERE id = ?`, p.ID)
	switch {
	case noRows(err):
	case err != nil:
		return 0, err
	case old.Deleted:
		return 0, httpx.BadRequest("That account was deleted.")
	case old.Seq > p.Seq:
		m = kept // an old copy never replaces a newer one
	}
	// An account is only ever matched by its key, never by its name, so nobody
	// can take over an account here by using the same name.
	if user == 0 {
		user, err = s.Auth.AddAccount(ctx, auth.UserInput{Name: p.Name, Email: p.Email, Role: pass.Role, AllLibraries: pass.AllLibraries, Libraries: pass.Libraries}, p.Hash)
	} else {
		err = s.Auth.AddLibraries(ctx, user, pass.AllLibraries, pass.Libraries)
	}
	if err == nil && p.CodeSet && (kept.Body == nil || old.Seq <= p.Seq) {
		err = s.Auth.SetTwoStep(ctx, user, p.Code)
	}
	if err != nil {
		return 0, err
	}
	return user, s.store(ctx, user, p.ID, m)
}

// check asks for the password. The key is nil for an account that is only here.
func (s *service) check(r *http.Request, u auth.User, password string) (Profile, string, ed25519.PrivateKey, error) {
	ctx := r.Context()
	var p Profile
	var hash string
	guard := "password:" + u.Name
	if s.Auth.Blocked(guard) {
		return p, hash, nil, httpx.TooMany("Too many failed attempts. Wait 15 minutes and try again.")
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, u.ID).Scan(&hash); err != nil {
		return p, hash, nil, err
	}
	ok, err := s.Auth.CheckPassword(ctx, hash, password)
	if err != nil {
		return p, hash, nil, err
	}
	if !ok {
		s.Auth.Failed(guard)
		return p, hash, nil, httpx.BadRequest("Your password is not right.")
	}
	p, _, err = s.profileOf(ctx, u.ID)
	if noRows(err) {
		return p, hash, nil, nil
	}
	if err != nil {
		return p, hash, nil, err
	}
	key, err := p.unseal(password)
	if err != nil {
		return p, hash, nil, httpx.Conflict("Your password was reset on this server, so this account can no longer change your other servers.")
	}
	return p, hash, key, nil
}
