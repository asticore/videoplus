package arr

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// PasteInput is a download a person brings along: a link, or the file itself.
type PasteInput struct {
	Link     string `json:"link"`     // magnet link, or http(s) address of a .torrent or .nzb
	Name     string `json:"name"`     // of the uploaded file
	File     []byte `json:"file"`     // the uploaded .torrent or .nzb
	Category string `json:"category"` // a library kind, or other
	Library  int64  `json:"library"`  // 0 is the first of the kind
	Root     string `json:"root"`     // a folder of the library, or empty for the first
	Paused   bool   `json:"paused"`   // wait until a person starts it
}

// stateDone is a pasted download that needs nothing more. It stays in the queue
// until a person removes it, so nothing is deleted on its own.
const stateDone = "completed"

// read turns what was pasted into a file for a download program.
func (in PasteInput) read(ctx context.Context) (indexer.File, indexer.Protocol, string, error) {
	file, name := indexer.File{Data: in.File}, in.Name
	if link := strings.TrimSpace(in.Link); link != "" {
		u, err := url.Parse(link)
		if err != nil || u.Scheme != "magnet" && u.Scheme != "http" && u.Scheme != "https" {
			return file, "", "", httpx.BadRequest("Paste a magnet link, or an http or https address of a .torrent or .nzb file.")
		}
		if file, err = (indexer.Config{}).Fetch(ctx, link); err != nil {
			return file, "", "", httpx.BadRequest("Could not get that: %s", sentence(err))
		}
		name = path.Base(u.Path)
	}
	if file.Magnet != "" {
		if u, err := url.Parse(file.Magnet); err == nil && u.Query().Get("dn") != "" {
			name = u.Query().Get("dn")
		}
		return file, indexer.Torrent, name, nil
	}
	switch head := bytes.TrimSpace(file.Data); {
	case bytes.HasPrefix(head, []byte("d")):
		return file, indexer.Torrent, strings.TrimSuffix(name, ".torrent"), nil
	case bytes.Contains(head[:min(len(head), 2000)], []byte("<nzb")):
		return file, indexer.Usenet, strings.TrimSuffix(name, ".nzb"), nil
	}
	return file, "", "", httpx.BadRequest("That is not a magnet link, a torrent file or an NZB file.")
}

func (s *Service) handlePaste(w http.ResponseWriter, r *http.Request) error {
	var in PasteInput
	// A torrent of a large season can be a few megabytes.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&in); err != nil {
		return httpx.BadRequest("That could not be read. A file can be up to 10 MB.")
	}
	if err := s.paste(r.Context(), auth.From(r.Context()), in); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *Service) paste(ctx context.Context, u auth.User, in PasteInput) error {
	p := pasted{Pick: Pick{Indexer: "Added by hand"}, paused: in.Paused}
	if err := s.direct(ctx, u, &p, in.Category, in.Library, in.Root); err != nil {
		return err
	}
	var err error
	if p.file, p.Protocol, p.name, err = in.read(ctx); err != nil {
		return err
	}
	return s.receive(ctx, p)
}

// pasted is a download that is for no title.
type pasted struct {
	Pick
	file    indexer.File
	name    string
	paused  bool
	client  int64 // the program a source wants, or 0
	ratio   float64
	hours   int
	private bool
}

// direct chooses the library a download goes to.
func (s *Service) direct(ctx context.Context, u auth.User, p *pasted, kind string, lib int64, root string) error {
	p.To = kind
	if kind == "other" {
		return nil
	}
	k, ok := kindOf(kind)
	if !ok || u.ID != 0 && !s.shows(auth.WithUser(ctx, u), k) {
		return httpx.BadRequest("Choose which library it is for, or other.")
	}
	var err error
	p.private = k.Private
	p.Library, p.Root, err = s.target(ctx, u, kind, lib, root)
	return err
}

// receive hands a download to a program and puts it in the queue.
func (s *Service) receive(ctx context.Context, p pasted) error {
	conf, cl, err := s.client(ctx, p.Protocol, nil, p.client)
	if err != nil {
		return err
	}
	add := download.Add{File: p.file, Top: true, Paused: p.paused || conf.Paused, SeedRatio: p.ratio, SeedHours: p.hours}
	if p.Protocol == indexer.Torrent {
		if add.Hash, err = p.file.Hash(); err != nil {
			return httpx.BadRequest("That torrent can't be read.")
		}
		p.Hash = add.Hash
		if p.To != "games" && p.To != "other" {
			own, err := s.downloadSettings(ctx)
			if err != nil {
				return err
			}
			if bad := own.refuses(p.file); bad != "" {
				return httpx.BadRequest("It holds %s, a kind of file you refuse. To download it anyway, choose no library.", filepath.Base(bad))
			}
		}
	}
	name := folderName(p.name)
	if name == "" {
		name = folderName(add.Hash)
	}
	if name == "" {
		name = "Download"
	}
	add.Name, p.Name = name, name
	id, err := cl.Add(ctx, add)
	if err != nil {
		return httpx.Unavailable("%s did not take the download: %s", conf.Name, sentence(err))
	}
	now := db.Now()
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO arr_grabs (units, client_id, download_id, release, state, size, remaining, added_at, changed_at) VALUES ('[]',?,?,?,?,?,?,?,?)`,
			conf.ID, id, toJSON(p.Pick), download.Queued, p.Size, p.Size, now, now); err != nil {
			return err
		}
		return s.tag(ctx, tx, conf.ID, id, p.Library, p.private, name)
	}); err != nil {
		return err
	}
	s.changed("arr.queue")
	s.wake()
	return nil
}

// folderName makes a name that is safe as one folder.
func folderName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return ' '
		}
		return r
	}, s)
	s = strings.ToValidUTF8(s[:min(len(s), 150)], "")
	return strings.Trim(s, " .")
}

// followPasted keeps a pasted download up to date. d is nil when the program no
// longer has it.
func (s *Service) followPasted(ctx context.Context, c download.Config, g Grab, d *download.Download) (bool, error) {
	if g.State == stateImporting || g.State == stateDone || g.State == stateAttention {
		return false, nil
	}
	if d == nil {
		if g.Strikes < 6 { // it can take a moment to show up
			_, err := s.db.ExecContext(ctx, `UPDATE arr_grabs SET strikes = strikes + 1 WHERE id = ?`, g.ID)
			return false, err
		}
		return true, s.forget(ctx, g)
	}
	state, message, at := string(d.State), d.Message, c.Local(d.Path)
	if d.State == download.Completed && g.Release.To == "other" {
		message = "Saved in " + at
	} else if d.State == download.Completed {
		state = stateImporting
	}
	if state == g.State && d.Left == g.Remaining && message == g.Message && d.Size == g.Size {
		return false, nil
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_grabs SET state = ?, message = ?, size = ?, remaining = ?, eta = ?, path = ?, changed_at = ?, strikes = 0 WHERE id = ?`,
		state, message, d.Size, d.Left, d.ETA, at, db.Now(), g.ID); err != nil {
		return false, err
	}
	if state == stateImporting {
		return true, s.jobs.Add(ctx, "arr.import", fmt.Sprint(g.ID), importPayload{Grab: g.ID})
	}
	return true, nil
}

// importPasted copies the videos and subtitles into the chosen library. The
// download stays where it is, and no file is replaced.
func (s *Service) importPasted(ctx context.Context, g Grab) error {
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	if !exists(g.Release.Root) {
		return fmt.Errorf("the library folder %s can't be reached", g.Release.Root)
	}
	if _, err := os.Stat(g.Path); g.Path == "" || err != nil {
		return fmt.Errorf("%s says the files are in %q, which this computer can't see", g.Client, g.Path)
	}
	k, ok := kindOf(g.Release.To)
	if !ok {
		return fmt.Errorf("there is no %s library", g.Release.To)
	}
	how := "copy"
	if conf.Hardlinks {
		how = "hardlink"
	}
	dir := filepath.Join(g.Release.Root, g.Release.Name)
	videos := 0
	err = filepath.WalkDir(g.Path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		ext := strings.ToLower(filepath.Ext(p))
		video := slices.Contains(k.Extensions, ext)
		if strings.HasPrefix(d.Name(), ".") || !video && !slices.Contains(strings.Split(conf.Extras, ","), strings.TrimPrefix(ext, ".")) {
			return nil
		}
		rel, err := filepath.Rel(g.Path, p)
		if err != nil {
			return err
		}
		if rel == "." { // the download is one file
			rel = d.Name()
		}
		if video {
			videos++
		}
		dst := filepath.Join(dir, rel)
		if exists(dst) { // copied before a restart, or already there
			return nil
		}
		_, err = s.place(ctx, conf, p, dst, how)
		return err
	})
	if err != nil {
		return err
	}
	if videos == 0 {
		return fmt.Errorf("there is nothing in it for a library with %s. The files are in %s", strings.ToLower(k.Name), g.Path)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_grabs SET state = ?, message = ? WHERE id = ?`, stateDone, "Copied to "+dir, g.ID); err != nil {
		return err
	}
	s.changed("arr.queue")
	return s.scan(ctx, g.Release.Library)
}
