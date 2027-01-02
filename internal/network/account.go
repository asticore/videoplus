package network

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// minShared is the shortest password for an account that lives on several
// servers, because each of them holds its hash.
const minShared = 12

// save stores a profile and hands it back signed.
func (s *service) save(ctx context.Context, user int64, p Profile, key ed25519.PrivateKey) (Signed, error) {
	m := sign(key, "profile", p)
	return m, s.store(ctx, user, p.ID, m)
}

func (s *service) store(ctx context.Context, user int64, id string, m Signed) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var owner any
	if user > 0 {
		owner = user
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO network_profiles (id, user_id, doc) VALUES (?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET doc = excluded.doc, user_id = coalesce(excluded.user_id, user_id)`, id, owner, string(raw))
	return err
}

// unlock opens the signed-in person's profile with their password, and makes one
// the first time.
func (s *service) unlock(ctx context.Context, u auth.User, password string) (Profile, ed25519.PrivateKey, error) {
	var none Profile
	guard := "password:" + u.Name
	if s.Auth.Blocked(guard) {
		return none, nil, httpx.TooMany("Too many failed attempts. Wait 15 minutes and try again.")
	}
	var hash, email string
	if err := s.DB.QueryRowContext(ctx, `SELECT password_hash, coalesce(email, '') FROM users WHERE id = ?`, u.ID).Scan(&hash, &email); err != nil {
		return none, nil, err
	}
	ok, err := s.Auth.CheckPassword(ctx, hash, password)
	if err != nil {
		return none, nil, err
	}
	if !ok {
		s.Auth.Failed(guard)
		return none, nil, httpx.BadRequest("Your password is not right.")
	}
	if len([]rune(password)) < minShared {
		return none, nil, httpx.BadRequest("An account used on several servers needs a password of at least %d characters. Change your password first.", minShared)
	}
	p, _, err := s.profileOf(ctx, u.ID)
	if noRows(err) {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return none, nil, err
		}
		p = Profile{ID: idOf(pub), Key: pub, Name: u.Name, Email: email, Hash: hash}
		p.seal(key, password)
		if p.Code, err = s.Auth.TwoStep(ctx, u.ID, password); err != nil {
			return none, nil, err
		}
		p.CodeSet = p.Code != nil
		return p, key, nil
	}
	if err != nil {
		return none, nil, err
	}
	key, err := p.unseal(password)
	if err != nil {
		return none, nil, httpx.Conflict("Your password was reset on this server, so this account can no longer change your other servers. Ask for a new access file.")
	}
	p.Email = email
	if !p.CodeSet {
		// Two-step sign-in that was on before the account was shared.
		if p.Code, err = s.Auth.TwoStep(ctx, u.ID, password); err != nil {
			return none, nil, err
		}
		p.CodeSet = p.Code != nil
	}
	return p, key, nil
}

// publish signs a changed profile and sends it to every server on it. A server
// that is off gets it the next time the two talk.
func (s *service) publish(ctx context.Context, user int64, p Profile, key ed25519.PrivateKey) error {
	p.Seq++
	m, err := s.save(ctx, user, p, key)
	if err != nil {
		return err
	}
	me, err := s.me(ctx)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	for _, r := range p.Servers {
		to, err := server(r)
		if err != nil || to.ID == me {
			continue
		}
		if newer, _, err := s.known(ctx, to.ID); err == nil && newer.Seq > to.Seq {
			to = newer
		}
		// Kept until that server has it, in case it is off now.
		if _, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO network_pending (profile_id, server_id) VALUES (?, ?)`, p.ID, to.ID); err != nil {
			return err
		}
		go s.deliver(ctx, to, p.ID, m)
	}
	return nil
}

// emailChanged sends a new address to the person's other servers.
func (s *service) emailChanged(ctx context.Context, id int64, password string) {
	p, _, err := s.profileOf(ctx, id)
	if noRows(err) {
		return
	}
	var key ed25519.PrivateKey
	if err == nil {
		key, err = p.unseal(password)
	}
	if err == nil {
		err = s.DB.QueryRowContext(ctx, `SELECT coalesce(email, '') FROM users WHERE id = ?`, id).Scan(&p.Email)
	}
	if err == nil {
		err = s.publish(ctx, id, p, key)
	}
	if err != nil {
		s.Log.Error("could not send a new email address to the other servers", "error", err)
	}
}

// twoStepChanged sends two-step sign-in, on or off, to the other servers.
func (s *service) twoStepChanged(ctx context.Context, id int64, password string) {
	p, _, err := s.profileOf(ctx, id)
	if noRows(err) {
		return
	}
	var key ed25519.PrivateKey
	if err == nil {
		key, err = p.unseal(password)
	}
	if err == nil {
		p.Code, err = s.Auth.TwoStep(ctx, id, password)
		p.CodeSet = true
	}
	if err == nil {
		err = s.publish(ctx, id, p, key)
	}
	if err != nil {
		s.Log.Error("could not send two-step sign-in to the other servers", "error", err)
	}
}

// checkNew keeps the password of a travelling account long, because other
// servers hold its hash.
func (s *service) checkNew(ctx context.Context, id int64, password string) error {
	_, _, err := s.profileOf(ctx, id)
	if noRows(err) {
		return nil
	}
	if err == nil && len([]rune(password)) < minShared {
		err = httpx.BadRequest("This account is used on several servers, so its password needs at least %d characters.", minShared)
	}
	return err
}

func (s *service) passwordChanged(ctx context.Context, id int64, old, new string) {
	p, _, err := s.profileOf(ctx, id)
	if noRows(err) {
		return
	}
	var key ed25519.PrivateKey
	if err == nil {
		key, err = p.unseal(old)
	}
	if err == nil {
		err = s.DB.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, id).Scan(&p.Hash)
	}
	if err == nil {
		p.seal(key, new)
		if p.Code != nil {
			p.Code, err = s.Auth.Reseal(ctx, p.Code, old, new)
		}
	}
	if err == nil {
		err = s.publish(ctx, id, p, key)
	}
	if err != nil {
		s.Log.Error("could not send a new password to the other servers", "error", err)
	}
}

// accept takes a profile from another server. Only a newer one that the account
// itself signed changes anything.
func (s *service) accept(ctx context.Context, m Signed) error {
	p, err := profile(m)
	if err != nil {
		return httpx.BadRequest("That account update is not valid.")
	}
	s.write.Lock()
	defer s.write.Unlock()
	old, _, err := s.read(ctx, `SELECT doc FROM network_profiles WHERE id = ?`, p.ID)
	if noRows(err) {
		return httpx.NotFound("That account is not on this server.")
	}
	if err != nil {
		return err
	}
	if p.Seq <= old.Seq || old.Deleted {
		return nil
	}
	var user int64
	if err := s.DB.QueryRowContext(ctx, `SELECT coalesce(user_id, 0) FROM network_profiles WHERE id = ?`, p.ID).Scan(&user); err != nil {
		return err
	}
	if user != 0 && p.Deleted {
		err = s.Auth.Remove(ctx, user)
		var keep *httpx.Error
		if errors.As(err, &keep) {
			s.Log.Warn("kept a deleted account, because it is the only admin", "name", p.Name)
		} else if err != nil {
			return err
		}
	} else if user != 0 {
		if err := s.Auth.SyncAccount(ctx, user, strings.TrimSpace(p.Name), p.Email, p.Hash); err != nil {
			return err
		}
		if p.CodeSet {
			if err := s.Auth.SetTwoStep(ctx, user, p.Code); err != nil {
				return err
			}
		}
	}
	return s.store(ctx, 0, p.ID, m)
}
