package photos

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// Spot is one or more photos that are close together on the map.
type Spot struct {
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Count   int     `json:"count"`
	Cover   int64   `json:"cover"` // the newest photo
	Version string  `json:"version"`
	South   float64 `json:"south"`
	West    float64 `json:"west"`
	North   float64 `json:"north"`
	East    float64 `json:"east"`
}

type Spots struct {
	Spots   []Spot `json:"spots"`
	NoPlace int    `json:"noPlace"` // photos that match, but have no place
}

// mercator turns a place into map coordinates from 0 to 1.
func mercator(lat, lon float64) (x, y float64) {
	lat = min(85, max(-85, lat)) * math.Pi / 180
	return lon/360 + 0.5, 0.5 - math.Log(math.Tan(lat)+1/math.Cos(lat))/(2*math.Pi)
}

func (s *service) handleMap(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	f, err := parseFilter(r)
	if err != nil {
		return err
	}
	where, args, err := s.where(ctx, u, f)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.item_id, p.lat, p.lon`+from+`WHERE `+where+` AND p.lat IS NOT NULL ORDER BY p.taken_at DESC, p.item_id DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	// The world is 512 points wide at zoom 0, and a group covers 96 of them.
	cells := math.Exp2(float64(httpx.QueryInt(r, "zoom", 2, 0, 22))) * 512 / 96
	type cell struct{ x, y int }
	at := map[cell]int{}
	out := Spots{Spots: []Spot{}}
	for rows.Next() {
		var id int64
		var lat, lon float64
		if err := rows.Scan(&id, &lat, &lon); err != nil {
			return err
		}
		x, y := mercator(lat, lon)
		c := cell{int(x * cells), int(y * cells)}
		i, ok := at[c]
		if !ok {
			i = len(out.Spots)
			at[c] = i
			out.Spots = append(out.Spots, Spot{Cover: id, South: lat, North: lat, West: lon, East: lon})
		}
		p := &out.Spots[i]
		p.Count++
		p.Lat += (lat - p.Lat) / float64(p.Count)
		p.Lon += (lon - p.Lon) / float64(p.Count)
		p.South, p.North, p.West, p.East = min(p.South, lat), max(p.North, lat), min(p.West, lon), max(p.East, lon)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(out.Spots) <= 500 {
		for i := range out.Spots {
			list, err := s.query(ctx, u, `WHERE p.item_id = ?`, out.Spots[i].Cover)
			if err != nil {
				return err
			}
			if len(list) == 1 {
				out.Spots[i].Version = list[0].Version
			}
		}
	}
	f.South, f.North, f.West, f.East, f.NoPlace = nil, nil, nil, nil, true
	if where, args, err = s.where(ctx, u, f); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*)`+from+`WHERE `+where, args...).Scan(&out.NoPlace); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// Label is the name of a town on the built-in map.
type Label struct {
	Name    string  `json:"name"`
	Country string  `json:"country"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	People  int     `json:"people"`
}

// handleLabels names the largest towns in view, or finds towns by name.
func (s *service) handleLabels(w http.ResponseWriter, r *http.Request) error {
	f, err := parseFilter(r)
	if err != nil {
		return err
	}
	a, err := s.atlas()
	if err != nil {
		return err
	}
	name := strings.ToLower(f.Text)
	best := make([]*city, 0, 61)
	for i := range a.cities {
		c := &a.cities[i]
		if name != "" {
			if !strings.HasPrefix(strings.ToLower(c.name), name) {
				continue
			}
		} else if f.South == nil || f.North == nil || f.West == nil || f.East == nil || c.lat < *f.South || c.lat > *f.North || c.lon < *f.West || c.lon > *f.East {
			continue
		}
		if len(best) == 60 && c.people <= best[59].people {
			continue
		}
		at := len(best)
		for at > 0 && best[at-1].people < c.people {
			at--
		}
		best = append(best, nil)
		copy(best[at+1:], best[at:])
		best[at] = c
		best = best[:min(60, len(best))]
	}
	out := make([]Label, len(best))
	for i, c := range best {
		out[i] = Label{c.name, a.countries[c.country][1], c.lat, c.lon, c.people * 100}
	}
	return httpx.JSON(w, out)
}

// MapSource is where the map comes from. The built-in map never asks anyone
// else. Tiles from other sources go through this server, which keeps them, so
// the source sees the server and never the people who look at photos.
type MapSource struct {
	Kind   string `json:"kind"`   // builtin, openfreemap or custom
	URL    string `json:"url"`    // for custom: a tile address with {z}, {x} and {y}
	Credit string `json:"credit"` // text the source asks to show
}

const mapKey = "photos.map"

type tileSource struct {
	s      *service
	client *http.Client
	mu     sync.Mutex
	planet string // the current OpenFreeMap tile address
	until  time.Time
}

func newTileSource(s *service) *tileSource {
	return &tileSource{s: s, client: &http.Client{Timeout: 20 * time.Second}}
}

func (s *service) mapSource(ctx context.Context) (MapSource, error) {
	m, err := settings.Get(ctx, s.db, mapKey, MapSource{Kind: "builtin"})
	if m.Kind == "openfreemap" {
		m.Credit = "OpenFreeMap © OpenMapTiles Data from OpenStreetMap"
	}
	return m, err
}

func (s *service) handleMapSource(w http.ResponseWriter, r *http.Request) error {
	m, err := s.mapSource(r.Context())
	if err != nil {
		return err
	}
	if !auth.From(r.Context()).Admin() && m.URL != "" { // it can hold a key
		m.URL = "hidden" + tileExt(m.URL)
	}
	return httpx.JSON(w, m)
}

func (s *service) handleSetMapSource(w http.ResponseWriter, r *http.Request) error {
	var in MapSource
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	switch in.Kind {
	case "builtin", "openfreemap":
		in.URL, in.Credit = "", ""
	case "custom":
		in.URL = strings.TrimSpace(in.URL)
		u, err := url.Parse(in.URL)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || !strings.Contains(in.URL, "{z}") || !strings.Contains(in.URL, "{x}") || !strings.Contains(in.URL, "{y}") {
			return httpx.BadRequest("Write a web address that has {z}, {x} and {y} in it.")
		}
		if strings.HasSuffix(u.Hostname(), "tile.openstreetmap.org") {
			return httpx.BadRequest("OpenStreetMap's own tile server does not allow apps to fetch tiles this way. Choose OpenFreeMap, which shows the same data.")
		}
		if len(in.Credit) > 300 {
			return httpx.BadRequest("That credit is too long.")
		}
	default:
		return httpx.BadRequest("kind must be builtin, openfreemap or custom.")
	}
	if err := settings.Set(r.Context(), s.db, mapKey, in); err != nil {
		return err
	}
	return s.handleMapSource(w, r)
}

func tileExt(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ".png"
	}
	if e := ext(u.Path); e == ".pbf" || e == ".mvt" {
		return ".pbf"
	}
	return ".png"
}

func (t *tileSource) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "VideoPlus")
	res, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNoContent || res.StatusCode == http.StatusNotFound {
		return nil, nil // nothing there, such as open sea
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the map source answered %s", res.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err == nil && int64(len(raw)) > limit {
		err = errors.New("the map source sent too much")
	}
	return raw, err
}

func (t *tileSource) template(ctx context.Context, m MapSource) (string, error) {
	if m.Kind == "custom" {
		return m.URL, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.planet != "" && time.Now().Before(t.until) {
		return t.planet, nil
	}
	raw, err := t.get(ctx, "https://tiles.openfreemap.org/planet", 1<<20)
	if err != nil {
		if t.planet != "" {
			return t.planet, nil
		}
		return "", err
	}
	var info struct{ Tiles []string }
	if err := json.Unmarshal(raw, &info); err != nil || len(info.Tiles) == 0 || !strings.HasPrefix(info.Tiles[0], "https://tiles.openfreemap.org/") {
		return "", errors.New("the map source sent something unexpected")
	}
	t.planet, t.until = info.Tiles[0], time.Now().Add(24*time.Hour)
	return t.planet, nil
}

const tileDays = 30

func (s *service) handleTile(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var n [3]int
	for i, name := range []string{"z", "x", "y"} {
		v, err := strconv.Atoi(r.PathValue(name))
		if err != nil || v < 0 {
			return httpx.NotFound("There is no such map tile.")
		}
		n[i] = v
	}
	if n[0] > 20 || n[1] >= 1<<n[0] || n[2] >= 1<<n[0] {
		return httpx.NotFound("There is no such map tile.")
	}
	m, err := s.mapSource(ctx)
	if err != nil {
		return err
	}
	if m.Kind == "builtin" {
		return httpx.NotFound("The built-in map has no tiles.")
	}
	sum := sha256.Sum256([]byte(m.Kind + m.URL))
	file := filepath.Join(s.cache, "large", "tiles", hex.EncodeToString(sum[:4]), fmt.Sprintf("%d-%d-%d", n[0], n[1], n[2]))
	raw, err := os.ReadFile(file)
	info, statErr := os.Stat(file)
	if err != nil || statErr != nil || time.Since(info.ModTime()) > tileDays*24*time.Hour {
		address, err := s.tiles.template(ctx, m)
		if err == nil {
			address = strings.NewReplacer("{z}", strconv.Itoa(n[0]), "{x}", strconv.Itoa(n[1]), "{y}", strconv.Itoa(n[2])).Replace(address)
			var fresh []byte
			if fresh, err = s.tiles.get(ctx, address, 5<<20); err == nil {
				raw = fresh
				if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o750), os.WriteFile(file, raw, 0o640)); err != nil {
					return err
				}
			}
		}
		if err != nil && raw == nil { // an old tile is better than none
			return httpx.Unavailable("The map source did not answer.")
		}
	}
	if len(raw) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	ct := "application/x-protobuf"
	if m.Kind == "custom" && tileExt(m.URL) == ".png" {
		if ct = http.DetectContentType(raw); !strings.HasPrefix(ct, "image/") {
			return httpx.Unavailable("The map source did not send a picture.")
		}
	}
	w.Header().Set("Content-Type", ct)
	if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, err = w.Write(raw)
	return err
}
