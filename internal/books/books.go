// Package books adds ebook, comic and audiobook libraries, with readers in the
// web app, progress shared with KOReader, and sending books to an e-reader.
package books

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sync"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/mail"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module starts switched off.
var Module = module.Module{
	ID:          "books",
	Name:        "Books",
	Description: "Ebooks, comics, manga and audiobooks, with readers, KOReader sync and sending to an e-reader.",
	Migrations:  sub(),
	Init:        initModule,
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

var (
	bookTypes  = []string{".epub", ".pdf", ".cbz", ".cbr"}
	audioTypes = []string{".m4b", ".m4a", ".mp3", ".flac", ".ogg", ".opus"}
)

type service struct {
	db    *sql.DB
	log   *slog.Logger
	hub   *events.Hub
	jobs  *jobs.Queue
	lib   *library.Service
	nodes *nodes.Registry
	auth  *auth.Service
	mail  *mail.Sender

	images string // folder for covers
	pages  string // folder for unpacked CBR files
	unpack sync.Mutex
}

func initModule(d module.Deps) (module.Parts, error) {
	data, err := filepath.Abs(filepath.Join(d.Config.DataDir, "books"))
	if err != nil {
		return module.Parts{}, err
	}
	s := &service{db: d.DB, log: d.Log, hub: d.Hub, jobs: d.Jobs, lib: d.Library, nodes: d.Nodes, auth: d.Auth, mail: d.Auth.Mail,
		images: filepath.Join(data, "images"), pages: filepath.Join(data, "pages")}
	kinds := []string{"books", "audiobooks"}
	meta := func(column string) string {
		return "(SELECT " + column + " FROM books_meta m WHERE m.item_id = i.id)"
	}
	done := "EXISTS (SELECT 1 FROM books_progress p WHERE p.item_id = i.id AND p.user_id = {user} AND "
	d.Library.AddFields(
		library.Field{ID: "author", Name: "Author", Type: "tag", Kinds: kinds, SQL: meta("nullif(m.author, '')")},
		library.Field{ID: "series", Name: "Series", Type: "tag", Kinds: kinds, SQL: meta("nullif(m.series, '')")},
		library.Field{ID: "volume", Name: "Number in the series", Type: "number", Kinds: kinds, SQL: meta("nullif(m.number, 0)")},
		library.Field{ID: "finished", Name: "Finished", Type: "yesno", Kinds: kinds, SQL: done + "p.completed = 1)"},
		library.Field{ID: "reading", Name: "Started", Type: "yesno", Kinds: kinds, SQL: done + "p.completed = 0 AND p.percent > 0)"},
		library.Field{ID: "noauthor", Name: "No author", Type: "yesno", Kinds: kinds, SQL: "coalesce(" + meta("m.author || m.series") + ", '') = ''"},
	)
	key := s.googleKey
	googleKey.Store(&key)
	return module.Parts{
		Kinds: []library.Kind{
			{ID: "books", Name: "Books and comics", Extensions: bookTypes, Identify: identifyBook, Page: "/books", PageName: "Books", NoSearch: true},
			{ID: "audiobooks", Name: "Audiobooks", Extensions: audioTypes, Probe: true, Identify: identifyAudio, Page: "/books", PageName: "Books", NoSearch: true},
		},
		Jobs:   map[string]jobs.Handler{"books.read": {MaxAttempts: 3, Run: s.runRead}},
		Routes: append(s.routes(), s.opdsRoutes()...),
		Run:    s.run,
	}, nil
}

// run reads inside new books after each scan.
func (s *service) run(ctx context.Context) error {
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	// A restored or moved data folder keeps its covers.
	if _, err := s.db.ExecContext(ctx, `UPDATE item_images SET root = ?1 WHERE node_id = 1 AND root <> ?1 AND root LIKE ?2`,
		s.images, "%"+filepath.Join("books", "images")); err != nil {
		return err
	}
	s.queue(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-ch:
			if e.Type == "library.scanned" {
				s.queue(ctx)
			}
		}
	}
}

func (s *service) queue(ctx context.Context) {
	if err := s.jobs.Add(ctx, "books.read", "all", struct{}{}); err != nil && ctx.Err() == nil {
		s.log.Error("could not queue reading books", "error", err)
	}
}
