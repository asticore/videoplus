package convert

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

// TdarrSettings connect to a Tdarr server that someone already runs.
type TdarrSettings struct {
	URL string `json:"url"`
	Key string `json:"key"`
	// Tdarr may see the same files at another path.
	PathFrom string `json:"pathFrom"`
	PathTo   string `json:"pathTo"`
}

// Tdarr is what the web app shows about it. The key is never sent back.
type Tdarr struct {
	URL       string         `json:"url"`
	HasKey    bool           `json:"hasKey"`
	PathFrom  string         `json:"pathFrom"`
	PathTo    string         `json:"pathTo"`
	Connected bool           `json:"connected"`
	Problem   string         `json:"problem"`
	Queue     int64          `json:"queue"`
	Done      int64          `json:"done"`
	Failed    int64          `json:"failed"`
	SavedGB   float64        `json:"savedGB"`
	Libraries []TdarrLibrary `json:"libraries"`
}

type TdarrLibrary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var tdarrClient = &http.Client{Timeout: 20 * time.Second}

// call posts to Tdarr's API, which wraps every request in "data".
func (t TdarrSettings) call(ctx context.Context, path string, data, out any) error {
	raw, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", t.URL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if t.Key != "" {
		req.Header.Set("x-api-key", t.Key)
	}
	res, err := tdarrClient.Do(req)
	if err != nil {
		return fmt.Errorf("Tdarr could not be reached at %s", t.URL)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return fmt.Errorf("Tdarr did not accept the API key")
	case res.StatusCode >= 300:
		return fmt.Errorf("Tdarr answered %s", res.Status)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(out); err != nil {
		return fmt.Errorf("that address did not answer like Tdarr does")
	}
	return nil
}

func (s *service) tdarrSettings(ctx context.Context) (TdarrSettings, error) {
	return settings.Get(ctx, s.DB, tdarrKey, TdarrSettings{})
}

func (s *service) tdarr(ctx context.Context) (Tdarr, error) {
	set, err := s.tdarrSettings(ctx)
	out := Tdarr{URL: set.URL, HasKey: set.Key != "", PathFrom: set.PathFrom, PathTo: set.PathTo, Libraries: []TdarrLibrary{}}
	if err != nil || set.URL == "" {
		return out, err
	}
	var libs []struct {
		ID   string `json:"_id"`
		Name string `json:"name"`
	}
	var stats map[string]any
	err = set.call(ctx, "/api/v2/cruddb", map[string]string{"collection": "LibrarySettingsJSONDB", "mode": "getAll"}, &libs)
	if err == nil {
		err = set.call(ctx, "/api/v2/cruddb", map[string]string{"collection": "StatisticsJSONDB", "mode": "getById", "docID": "statistics"}, &stats)
	}
	if err != nil {
		out.Problem = sentence(err) + "."
		return out, nil
	}
	for _, l := range libs {
		out.Libraries = append(out.Libraries, TdarrLibrary{l.ID, l.Name})
	}
	num := func(name string) float64 {
		switch v := stats[name].(type) {
		case float64:
			return v
		case string:
			f, _ := strconv.ParseFloat(v, 64)
			return f
		}
		return 0
	}
	// Newer versions leave hidden libraries out of the "viewable" numbers.
	table := func(n string) int64 {
		if v := num("table" + n + "ViewableCount"); v > 0 {
			return int64(v)
		}
		return int64(num("table" + n + "Count"))
	}
	out.Connected = true
	out.Queue, out.Done, out.Failed, out.SavedGB = table("1")+table("4"), table("2")+table("5"), table("3")+table("6"), num("sizeDiff")
	return out, nil
}

// unsent lists files on the main host that Tdarr does not know about yet.
func (s *service) unsent(ctx context.Context, lib int64) ([]libraryFile, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT f.id, f.modified_at, f.root, f.rel FROM files f LEFT JOIN convert_sent t ON t.file_id = f.id
		WHERE f.library_id = ? AND f.node_id = ? AND f.missing_at IS NULL AND t.file_id IS NULL`, lib, nodes.LocalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []libraryFile
	for rows.Next() {
		var f libraryFile
		if err := rows.Scan(&f.id, &f.modified, &f.at.Root, &f.at.Rel); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// path is a file's name as Tdarr sees it. It is only text in a message, and
// nothing here opens it.
func (t TdarrSettings) path(l nodes.Location) string {
	p := strings.TrimRight(l.Root, `/\`) + "/" + l.Rel
	if rest, ok := strings.CutPrefix(p, t.PathFrom); ok && t.PathFrom != "" {
		p = t.PathTo + rest
	}
	return p
}

func (s *service) sendToTdarr(ctx context.Context, lib int64, tdarrLib string, minAge int64) (int, error) {
	set, err := s.tdarrSettings(ctx)
	if err != nil {
		return 0, err
	}
	if set.URL == "" {
		return 0, httpx.Conflict("Connect Tdarr first.")
	}
	files, err := s.unsent(ctx, lib)
	if err != nil {
		return 0, err
	}
	n := 0
	for len(files) > 0 {
		batch := files[:min(len(files), 200)]
		files = files[len(batch):]
		var paths []string
		var sent []libraryFile
		for _, f := range batch {
			if f.modified <= db.Now()-minAge {
				paths, sent = append(paths, set.path(f.at)), append(sent, f)
			}
		}
		if len(paths) == 0 {
			continue
		}
		// scanFolderWatcher adds just these files, and does not scan the library.
		if err := set.call(ctx, "/api/v2/scan-files", map[string]any{"scanConfig": map[string]any{"dbID": tdarrLib, "arrayOrPath": paths, "mode": "scanFolderWatcher"}}, nil); err != nil {
			return n, httpx.Unavailable("%s.", sentence(err))
		}
		for _, f := range sent {
			if _, err := s.DB.ExecContext(ctx, `INSERT OR REPLACE INTO convert_sent (file_id, modified) VALUES (?, ?)`, f.id, f.modified); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}
