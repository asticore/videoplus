package arr

import (
	"bytes"
	"context"
	"encoding/xml"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

// marker shows that a details file was written here, so it may be replaced or
// removed later. Files from other programs are left alone.
const marker = "<!-- written by Video Plus -->"

var pictureNames = []string{"poster.jpg", "fanart.jpg"}

// writeDetails puts details and pictures next to the media, so other programs
// show them too. It is a nicety, so problems only go to the log.
func (s *Service) writeDetails(ctx context.Context, conf Settings, k Kind, t Title, units []Unit, f File) {
	if k.NFO == nil || t.Path == "" {
		return
	}
	for rel, raw := range k.NFO(t, units, f) {
		p, err := below(t.Root, rel)
		if err != nil {
			continue
		}
		if old, err := os.ReadFile(p); err == nil && !bytes.Contains(old, []byte(marker)) {
			continue
		}
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			s.log.Warn("could not write details", "file", rel, "error", err)
			return
		}
		s.chmod(conf, p)
	}
	for i, addr := range []string{t.Poster, t.Backdrop} {
		p := filepath.Join(t.Root, filepath.FromSlash(t.Path), pictureNames[i])
		if addr == "" || exists(p) {
			continue
		}
		raw, err := s.picture(ctx, addr)
		if err == nil {
			err = os.WriteFile(p, raw, 0o644)
		}
		if err != nil {
			s.log.Warn("could not get a picture", "title", t.Title, "error", err)
			continue
		}
		s.chmod(conf, p)
	}
}

func (s *Service) picture(ctx context.Context, addr string) ([]byte, error) {
	c, err := fetch.Client("", 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
	if err != nil {
		return nil, err
	}
	raw, _, err := fetch.Do(c, req)
	return raw, err
}

// clearDetails removes the descriptions writeDetails added to a title's own
// folder. Pictures stay, because they can be the owner's own.
func (s *Service) clearDetails(t Title) {
	dir, err := below(t.Root, t.Path)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries { // only when nothing else is left
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || ext != ".nfo" && !slices.Contains(pictureNames, e.Name()) {
			return
		}
		if ext == ".nfo" {
			if raw, err := os.ReadFile(filepath.Join(dir, e.Name())); err != nil || !bytes.Contains(raw, []byte(marker)) {
				return
			}
		}
	}
	for _, e := range entries {
		if slices.Contains(pictureNames, e.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			s.log.Warn("could not remove details", "error", err)
		}
	}
	pruneDirs(t.Root, dir)
}

// nfoFile writes the XML that Kodi, Jellyfin and our own scanner read.
type nfoFile struct {
	XMLName   xml.Name
	Title     string   `xml:"title"`
	Original  string   `xml:"originaltitle,omitempty"`
	Year      int      `xml:"year,omitempty"`
	Season    *int     `xml:"season,omitempty"`
	Episode   *int     `xml:"episode,omitempty"`
	Plot      string   `xml:"plot,omitempty"`
	MPAA      string   `xml:"mpaa,omitempty"`
	Premiered string   `xml:"premiered,omitempty"`
	Aired     string   `xml:"aired,omitempty"`
	Studio    string   `xml:"studio,omitempty"`
	Genres    []string `xml:"genre,omitempty"`
	IDs       []nfoID  `xml:"uniqueid"`
}

type nfoID struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

func (n nfoFile) bytes(root string) []byte {
	n.XMLName = xml.Name{Local: root}
	raw, err := xml.MarshalIndent(n, "", "  ")
	if err != nil {
		return nil
	}
	return append([]byte(xml.Header+marker+"\n"), append(raw, '\n')...)
}

func titleNFO(t Title) nfoFile {
	n := nfoFile{Title: t.Title, Original: t.Original, Year: t.Year, Plot: t.Overview, MPAA: t.Rating, Premiered: t.Released, Studio: t.Network, Genres: t.Genres}
	for _, src := range []string{"tmdb", "imdb", "tvdb", "tvmaze"} {
		if v := t.IDs[src]; v != "" {
			n.IDs = append(n.IDs, nfoID{src, v})
		}
	}
	return n
}
