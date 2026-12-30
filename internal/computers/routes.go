package computers

import (
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

const linkFor = 24 * time.Hour

// Computer is the main host or a computer that joined it.
type Computer struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Main       bool   `json:"main"`
	Online     bool   `json:"online"`
	Paused     bool   `json:"paused"`
	Storage    bool   `json:"storage"` // shares folders
	Worker     bool   `json:"worker"`  // converts files
	Changes    bool   `json:"changes"` // converted files can replace the ones in its folders
	Platform   string `json:"platform"`
	Version    string `json:"version"`
	LastSeenAt *int64 `json:"lastSeenAt"`
	// Folders are the library folders on this computer.
	Folders []ComputerFolder `json:"folders"`
}

type ComputerFolder struct {
	Library string `json:"library"`
	Path    string `json:"path"`
}

type ComputerInput struct {
	Name   string `json:"name"`
	Paused bool   `json:"paused"`
}

// JoinLink lets one computer join.
type JoinLink struct {
	Link      string `json:"link"`
	ExpiresAt int64  `json:"expiresAt"`
	// LocalOnly means that the link only works in the same network, because no
	// domain or other public address is set up.
	LocalOnly bool `json:"localOnly"`
}

// Reach is how the main host recognises itself through a public address.
type Reach struct {
	ID string `json:"id"`
}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/computers", Access: httpx.Admin, Summary: "The main server and the computers that joined it", Resp: []Computer{}, Handle: s.handleList},
		{Method: "POST", Path: "/api/computers/links", Access: httpx.Admin, Summary: "Make a link that lets one computer join within a day", Resp: JoinLink{}, Handle: s.handleLink},
		{Method: "PUT", Path: "/api/computers/{id}", Access: httpx.Admin, Summary: "Rename, pause or resume a computer", Req: ComputerInput{}, Handle: s.handleUpdate},
		{Method: "DELETE", Path: "/api/computers/{id}", Access: httpx.Admin, Summary: "Remove a computer and cancel its key. Its files are not touched", Handle: s.handleRemove},
		{Method: "GET", Path: "/api/computers/connect", Summary: "Where joined computers connect, with a WebSocket and their own key", Handle: s.handleConnect},
		{Method: "GET", Path: "/api/computers/reach", Summary: "Shows that an address leads to this server", Resp: Reach{}, Handle: func(w http.ResponseWriter, _ *http.Request) error {
			return httpx.JSON(w, Reach{s.address.id})
		}},
		{Method: "GET", Path: "/api/computers/address", Access: httpx.Admin, Summary: "How this server is reached from outside", Resp: Address{}, Handle: s.handleAddress},
		{Method: "PUT", Path: "/api/computers/address", Access: httpx.Admin, Summary: "Choose how this server is reached from outside", Req: AddressInput{}, Resp: Address{}, Handle: s.handleSaveAddress},
		{Method: "GET", Path: "/api/computers/record", Access: httpx.Admin, Summary: "The domain record Video Plus looks after", Resp: Record{}, Handle: s.handleRecord},
		{Method: "PUT", Path: "/api/computers/record", Access: httpx.Admin, Summary: "Point a name at this server, at Cloudflare or DuckDNS", Req: RecordInput{}, Resp: Record{}, Handle: s.handleSaveRecord},
		{Method: "POST", Path: "/api/computers/address/check", Access: httpx.Admin, Summary: "Test the address, and get a certificate when needed. Can take two minutes", Resp: Check{}, Handle: s.handleCheck},
	}
}

func (s *service) handleList(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	rows, err := s.db.QueryContext(ctx, `SELECT n.id, n.name, n.storage, n.worker, n.platform, n.version, n.last_seen_at, coalesce(c.paused, 0), coalesce(c.changes, 0)
		FROM nodes n LEFT JOIN computers_state c ON c.node_id = n.id ORDER BY n.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out, at := []Computer{}, map[int64]int{}
	for rows.Next() {
		c := Computer{Folders: []ComputerFolder{}}
		if err := rows.Scan(&c.ID, &c.Name, &c.Storage, &c.Worker, &c.Platform, &c.Version, &c.LastSeenAt, &c.Paused, &c.Changes); err != nil {
			return err
		}
		if c.ID == nodes.LocalID {
			c.Main, c.Online, c.Changes = true, true, true
		}
		at[c.ID] = len(out)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	for id := range s.online {
		if i, ok := at[id]; ok {
			out[i].Online = true
		}
	}
	s.mu.Unlock()
	paths, err := s.db.QueryContext(ctx, `SELECT p.node_id, l.name, p.path FROM library_paths p JOIN libraries l ON l.id = p.library_id WHERE l.owner_id IS NULL ORDER BY l.name, p.path`)
	if err != nil {
		return err
	}
	defer paths.Close()
	for paths.Next() {
		var id int64
		var f ComputerFolder
		if err := paths.Scan(&id, &f.Library, &f.Path); err != nil {
			return err
		}
		if i, ok := at[id]; ok {
			out[i].Folders = append(out[i].Folders, f)
		}
	}
	if err := paths.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleLink(w http.ResponseWriter, r *http.Request) error {
	ctx, now := r.Context(), db.Now()
	key, err := s.key(ctx)
	if err != nil {
		return err
	}
	base, err := settings.Get(ctx, s.db, settings.PublicURL, "")
	if err != nil {
		return err
	}
	out := JoinLink{ExpiresAt: now + linkFor.Milliseconds(), LocalOnly: base == ""}
	if base == "" {
		base = localBase(r)
	}
	code := nodes.NewCode()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM computers_links WHERE expires_at <= ?`, now); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO computers_links (code_hash, created_by, expires_at) VALUES (?, ?, ?)`, hash(code), auth.From(ctx).ID, out.ExpiresAt); err != nil {
		return err
	}
	out.Link = nodes.JoinLink(base, code, key)
	return httpx.Created(w, out)
}

// localBase is the address the admin is using now. "localhost" means something
// else on another computer, so it becomes this computer's network address.
func localBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host, port = r.Host, ""
	}
	if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback() {
		if lan := lanIP(); lan != "" {
			host = lan
		}
	}
	if port == "" {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return scheme + "://" + host
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}

// lanIP is this computer's address in its own network. Nothing is sent.
func lanIP() string {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

func (s *service) handleUpdate(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in ComputerInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 64 {
		return httpx.BadRequest("Enter a name of up to 64 characters.")
	}
	if id == nodes.LocalID && in.Paused {
		return httpx.BadRequest("The main server cannot be paused.")
	}
	ctx := r.Context()
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET name = ? WHERE id = ?`, in.Name, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.NotFound("That computer was not found.")
	}
	if id != nodes.LocalID {
		s.mu.Lock()
		_, err = s.db.ExecContext(ctx, `INSERT INTO computers_state (node_id, paused) VALUES (?, ?) ON CONFLICT DO UPDATE SET paused = excluded.paused`, id, in.Paused)
		if l := s.online[id]; err == nil && l != nil {
			if in.Paused {
				s.nodes.Disconnect(id)
			} else {
				s.use(id, l)
			}
		}
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if !in.Paused {
			s.rescan(ctx, id)
		}
	}
	s.changed()
	return httpx.NoContent(w)
}

func (s *service) handleRemove(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if id == nodes.LocalID {
		return httpx.BadRequest("The main server cannot be removed.")
	}
	ctx := r.Context()
	libs, err := s.librariesOn(ctx, id, "1")
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.NotFound("That computer was not found.")
	}
	s.mu.Lock()
	if l := s.online[id]; l != nil {
		l.in.Close()
		delete(s.online, id)
	}
	s.nodes.Disconnect(id)
	s.mu.Unlock()
	// A scan hides the titles that are gone.
	for _, lib := range libs {
		if err := s.library.QueueScan(ctx, lib, false); err != nil {
			return err
		}
	}
	s.changed()
	return httpx.NoContent(w)
}
