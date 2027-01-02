package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// ask is a request from one server to another. It names the receiver and the
// time, so it cannot be replayed elsewhere or later.
type ask struct {
	To      string    `json:"to"`
	At      int64     `json:"at"`
	Profile string    `json:"profile,omitempty"`
	Since   int64     `json:"since,omitempty"`
	Doc     *Signed   `json:"doc,omitempty"`
	History []Watched `json:"history,omitempty"`
	Pass    *Pass     `json:"pass,omitempty"`

	// For copies between linked servers.
	Search string    `json:"search,omitempty"`
	Parent int64     `json:"parent,omitempty"`
	Item   int64     `json:"item,omitempty"`
	File   *PeerFile `json:"file,omitempty"`
	Offset int64     `json:"offset,omitempty"`

	// For passing copies along: the servers still to go, and those behind.
	Route []string `json:"route,omitempty"`
	Via   []string `json:"via,omitempty"`
}

// Envelope is a request signed by the server that sends it.
type Envelope struct {
	From    Signed `json:"from"` // its record
	Request Signed `json:"request"`
}

type answer struct {
	Record  Signed    `json:"record"`
	Doc     *Signed   `json:"doc,omitempty"`
	History []Watched `json:"history,omitempty"`
	People  []Person  `json:"people,omitempty"`

	Titles []Title    `json:"titles,omitempty"`
	Total  int        `json:"total,omitempty"`
	Files  []PeerFile `json:"files,omitempty"`
	Routes []Route    `json:"routes,omitempty"`
	Source string     `json:"source,omitempty"` // the server at the far end
}

// Person is someone on a linked server.
type Person struct {
	Profile string `json:"profile"`
	Name    string `json:"name"`
}

const clockSlack = 5 * 60 * 1000

// envelope signs a request to another server.
func (s *service) envelope(ctx context.Context, to Server, path string, a ask) (Envelope, error) {
	key, err := s.identity(ctx)
	if err != nil {
		return Envelope{}, err
	}
	mine, _, err := s.record(ctx, "")
	a.To, a.At = to.ID, db.Now()
	return Envelope{mine, sign(key, "ask:"+path, a)}, err
}

func (s *service) send(ctx context.Context, to Server, path string, a ask) (answer, error) {
	var out answer
	in, err := s.envelope(ctx, to, path, a)
	if err != nil {
		return out, err
	}
	if err := s.call(ctx, to, path, in, &out); err != nil {
		return out, err
	}
	if v, err := server(out.Record); err != nil || v.ID != to.ID {
		return out, httpx.BadRequest("%s answered as a different server.", to.Name)
	}
	_, err = s.remember(ctx, out.Record, false)
	return out, err
}

// receive checks who sent a request.
func (s *service) receive(w http.ResponseWriter, r *http.Request, path string) (from Server, record Signed, a ask, err error) {
	var in Envelope
	if err = httpx.Body(w, r, &in); err != nil {
		return
	}
	bad := httpx.Forbidden("That request could not be checked. Make sure both servers have the right time.")
	from, err = server(in.From)
	if err != nil || in.Request.open(from.Key, "ask:"+path, &a) != nil {
		return from, record, a, bad
	}
	me, err := s.me(r.Context())
	if err != nil {
		return
	}
	if a.To != me || a.At < db.Now()-clockSlack || a.At > db.Now()+clockSlack {
		return from, record, a, bad
	}
	return from, in.From, a, nil
}

func (s *service) reply(w http.ResponseWriter, r *http.Request, out answer) error {
	var err error
	if out.Record, _, err = s.record(r.Context(), ""); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// pull reads newer account changes and history from the person's other servers.
func (s *service) pull(ctx context.Context, user int64) error {
	p, m, err := s.profileOf(ctx, user)
	if noRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	me, err := s.me(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, r := range p.Servers {
		to, err := server(r)
		if err != nil || to.ID == me {
			continue
		}
		if newer, _, err := s.known(ctx, to.ID); err == nil && newer.Seq > to.Seq {
			to = newer
		}
		var since int64
		if err := s.DB.QueryRowContext(ctx, `SELECT since FROM network_read WHERE profile_id = ? AND server_id = ?`, p.ID, to.ID).Scan(&since); err != nil && !noRows(err) {
			return err
		}
		got, err := s.send(ctx, to, "peer/sync", ask{Profile: p.ID, Since: since, Doc: &m})
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		if got.Doc != nil {
			if newer, err := profile(*got.Doc); err == nil && newer.ID == p.ID {
				failed = errors.Join(failed, s.accept(ctx, *got.Doc))
			}
		}
		if err := s.keep(ctx, p.ID, got.History); err != nil {
			return err
		}
		for _, h := range got.History {
			since = max(since, h.UpdatedAt)
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO network_read (profile_id, server_id, since) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET since = excluded.since`, p.ID, to.ID, since); err != nil {
			return err
		}
	}
	return errors.Join(failed, s.apply(ctx, user, p.ID))
}

// handleSync answers another of a person's servers.
func (s *service) handleSync(w http.ResponseWriter, r *http.Request) error {
	from, record, a, err := s.receive(w, r, "peer/sync")
	if err != nil {
		return err
	}
	ctx := r.Context()
	// A newer copy signed by the account may be what adds the asking server.
	if a.Doc != nil {
		if newer, err := profile(*a.Doc); err == nil && newer.ID == a.Profile {
			if err := s.accept(ctx, *a.Doc); err != nil {
				return err
			}
		}
	}
	p, _, err := s.read(ctx, `SELECT doc FROM network_profiles WHERE id = ?`, a.Profile)
	// Only a server that the person added to the account may ask.
	if noRows(err) || err == nil && !p.lists(from.ID) {
		return httpx.Forbidden("That account is not shared with your server.")
	}
	if err != nil {
		return err
	}
	if _, err := s.remember(ctx, record, false); err != nil {
		return err
	}
	_, m, err := s.read(ctx, `SELECT doc FROM network_profiles WHERE id = ?`, a.Profile)
	if err != nil {
		return err
	}
	out := answer{Doc: &m}
	sent := a.History[:min(len(a.History), batch)]
	if err := s.keep(ctx, a.Profile, sent); err != nil {
		return err
	}
	var user int64
	if err := s.DB.QueryRowContext(ctx, `SELECT coalesce(user_id, 0) FROM network_profiles WHERE id = ?`, a.Profile).Scan(&user); err != nil {
		return err
	}
	if user != 0 {
		if err := s.place(ctx, user, sent); err != nil {
			return err
		}
		if out.History, err = s.history(ctx, user, a.Since, batch); err != nil {
			return err
		}
	}
	return s.reply(w, r, out)
}

func (s *service) handlePushProfile(w http.ResponseWriter, r *http.Request) error {
	var m Signed
	if err := httpx.Body(w, r, &m); err != nil {
		return err
	}
	if err := s.accept(r.Context(), m); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// handlePushRecord takes a new address from a server this one already knows.
func (s *service) handlePushRecord(w http.ResponseWriter, r *http.Request) error {
	var m Signed
	if err := httpx.Body(w, r, &m); err != nil {
		return err
	}
	v, err := server(m)
	if err != nil {
		return httpx.BadRequest("That server record is not valid.")
	}
	if _, _, err := s.known(r.Context(), v.ID); err != nil {
		return err
	}
	if _, err := s.remember(r.Context(), m, false); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) linked(r *http.Request, id string) error {
	_, linked, err := s.known(r.Context(), id)
	if noRows(err) || err == nil && !linked {
		return httpx.Forbidden("The two servers are not linked.")
	}
	return err
}

// handlePeople tells a linked server who has an account that can travel. Only
// names go; nothing about passwords or history.
func (s *service) handlePeople(w http.ResponseWriter, r *http.Request) error {
	from, _, _, err := s.receive(w, r, "peer/people")
	if err != nil {
		return err
	}
	if err := s.linked(r, from.ID); err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(r.Context(), `SELECT p.id, u.name FROM network_profiles p JOIN users u ON u.id = p.user_id ORDER BY u.name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var out answer
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.Profile, &p.Name); err != nil {
			return err
		}
		out.People = append(out.People, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return s.reply(w, r, out)
}

// handleOffer keeps access a linked server offers, until the person accepts it
// with their password.
func (s *service) handleOffer(w http.ResponseWriter, r *http.Request) error {
	from, _, a, err := s.receive(w, r, "peer/offer")
	if err != nil {
		return err
	}
	if err := s.linked(r, from.ID); err != nil {
		return err
	}
	if a.Pass == nil {
		return httpx.BadRequest("There is no offer in that request.")
	}
	if v, err := server(a.Pass.Server); err != nil || v.ID != from.ID {
		return httpx.BadRequest("A server can only offer access to itself.")
	}
	raw, err := json.Marshal(a.Pass)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(r.Context(), `INSERT INTO network_offers (user_id, server_id, pass) SELECT user_id, ?, ? FROM network_profiles WHERE id = ? AND user_id IS NOT NULL
		ON CONFLICT DO UPDATE SET pass = excluded.pass`, from.ID, string(raw), a.Profile)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.NotFound("That person is no longer there.")
	}
	var user int64
	if err := s.DB.QueryRowContext(r.Context(), `SELECT user_id FROM network_profiles WHERE id = ?`, a.Profile).Scan(&user); err != nil {
		return err
	}
	name, _, err := s.known(r.Context(), from.ID)
	if err != nil {
		return err
	}
	s.Auth.Notify(r.Context(), user, "You were offered access to a server", fmt.Sprintf("%.100s offered you access. Sign in to %s and open Your servers to accept it.", name.Name, auth.ServerName()))
	return s.reply(w, r, answer{})
}

// Link is a server this one works with.
type Link struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	URLs []string `json:"urls"`
}

func (s *service) links(ctx context.Context) ([]Link, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM network_servers WHERE linked = 1`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	out := []Link{}
	for _, id := range ids {
		v, _, err := s.known(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, Link{v.ID, v.Name, v.URLs})
	}
	return out, nil
}

func (s *service) handleLinks(w http.ResponseWriter, r *http.Request) error {
	out, err := s.links(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// handleAddLink reads a link file from another server's admin.
func (s *service) handleAddLink(w http.ResponseWriter, r *http.Request) error {
	var in Pass
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	to, err := server(in.Server)
	if err != nil || in.Videoplus != kindLink {
		return httpx.BadRequest("That is not a link file.")
	}
	mine, _, err := s.record(r.Context(), seenURL(r))
	if err != nil {
		return err
	}
	var theirs Signed
	if err := s.call(r.Context(), to, "peer/link", Redeem{Code: in.Code, Record: mine}, &theirs); err != nil {
		return err
	}
	if v, err := server(theirs); err != nil || v.ID != to.ID {
		return httpx.BadRequest("%s answered as a different server.", to.Name)
	}
	if _, err := s.remember(r.Context(), theirs, true); err != nil {
		return err
	}
	s.Auth.Audit(r, auth.From(r.Context()).Name, "Linked a server", to.Name)
	return httpx.NoContent(w)
}

// handlePeerLink is the other end of handleAddLink.
func (s *service) handlePeerLink(w http.ResponseWriter, r *http.Request) error {
	var in Redeem
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if _, err := server(in.Record); err != nil {
		return httpx.BadRequest("That server record is not valid.")
	}
	if _, err := s.spend(r, in.Code, kindLink); err != nil {
		return err
	}
	v, err := s.remember(r.Context(), in.Record, true)
	if err != nil {
		return err
	}
	s.Auth.Audit(r, v.Name, "Linked a server", "")
	mine, _, err := s.record(r.Context(), "")
	if err != nil {
		return err
	}
	return httpx.JSON(w, mine)
}

func (s *service) handleRemoveLink(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if _, err := s.DB.ExecContext(r.Context(), `UPDATE network_servers SET linked = 0 WHERE id = ?`, id); err != nil {
		return err
	}
	// Linking again must not bring back what it could copy.
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM network_shares WHERE server_id = ?`, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) linkedServer(r *http.Request) (Server, error) {
	v, linked, err := s.known(r.Context(), r.PathValue("id"))
	if err == nil && !linked {
		err = httpx.NotFound("That server is not linked.")
	}
	return v, err
}

func (s *service) handleLinkPeople(w http.ResponseWriter, r *http.Request) error {
	to, err := s.linkedServer(r)
	if err != nil {
		return err
	}
	got, err := s.send(r.Context(), to, "peer/people", ask{})
	if err != nil {
		return err
	}
	if got.People == nil {
		got.People = []Person{}
	}
	return httpx.JSON(w, got.People)
}

// Offer gives someone on a linked server access here.
type Offer struct {
	Profile string `json:"profile"`
	PassInput
}

func (s *service) handleSendOffer(w http.ResponseWriter, r *http.Request) error {
	to, err := s.linkedServer(r)
	if err != nil {
		return err
	}
	var in Offer
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	pass, err := s.newPass(r, kindAccess, in.PassInput)
	if err != nil {
		return err
	}
	if _, err := s.send(r.Context(), to, "peer/offer", ask{Profile: in.Profile, Pass: &pass}); err != nil {
		return err
	}
	s.Auth.Audit(r, auth.From(r.Context()).Name, "Offered access to someone on a linked server", to.Name)
	return httpx.NoContent(w)
}
