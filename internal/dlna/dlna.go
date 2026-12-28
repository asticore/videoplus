// Package dlna lets televisions and consoles on the local network browse and
// play chosen libraries. DLNA has no accounts, so it starts switched off, shares
// nothing until an admin picks libraries, and only answers the local network.
package dlna

import (
	"context"
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/settings"
)

// Module starts switched off, because anyone on the network can use it.
var Module = module.Module{
	ID: "dlna", Name: "Televisions (DLNA)",
	Description: "Play on televisions and consoles at home without signing in. Anyone on your network can see what you share.",
	Init:        start,
}

// Settings says which libraries are shared.
type Settings struct {
	Libraries []int64 `json:"libraries"`
}

const (
	settingsKey = "dlna.libraries"
	uuidKey     = "dlna.uuid"
	deviceType  = "urn:schemas-upnp-org:device:MediaServer:1"
	directory   = "urn:schemas-upnp-org:service:ContentDirectory:1"
	connections = "urn:schemas-upnp-org:service:ConnectionManager:1"
)

type service struct{ module.Deps }

func start(d module.Deps) (module.Parts, error) {
	s := &service{d}
	return module.Parts{Run: s.announce, Routes: []httpx.Route{
		{Method: "GET", Path: "/api/dlna/settings", Access: httpx.Admin, Summary: "Libraries shared with televisions", Resp: Settings{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/dlna/settings", Access: httpx.Admin, Summary: "Choose the libraries to share", Req: Settings{}, Handle: s.handleSave},
		{Method: "GET", Path: "/api/dlna/device.xml", Summary: "DLNA device description. Local network only", Handle: home(s.handleDevice)},
		{Method: "GET", Path: "/api/dlna/service.xml", Summary: "DLNA service description. Local network only", Handle: home(s.handleService)},
		{Method: "POST", Path: "/api/dlna/control", Summary: "DLNA browsing. Local network only", Handle: home(s.handleControl)},
		{Method: "GET", Path: "/api/dlna/file/{id}", Summary: "DLNA playback. Local network only", Handle: home(s.handleFile)},
	}}, nil
}

// atHome reports whether a request came straight from the local network, not
// through a proxy or tunnel.
func atHome(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("Cf-Connecting-Ip") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

func home(h func(http.ResponseWriter, *http.Request) error) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		if !atHome(r) {
			return httpx.NotFound("That was not found.")
		}
		return h(w, r)
	}
}

func (s *service) shared(ctx context.Context) ([]int64, error) {
	return settings.Get(ctx, s.DB, settingsKey, []int64{})
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	list, err := s.shared(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, Settings{list})
}

func (s *service) handleSave(w http.ResponseWriter, r *http.Request) error {
	var in Settings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Libraries == nil {
		in.Libraries = []int64{}
	}
	for _, id := range in.Libraries {
		var ok bool
		// Private libraries belong to their owner and are never broadcast.
		if err := s.DB.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM libraries WHERE id = ? AND owner_id IS NULL)`, id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return httpx.BadRequest("Only shared libraries can be shown on televisions.")
		}
	}
	if err := settings.Set(r.Context(), s.DB, settingsKey, in.Libraries); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// viewer is who a television acts as: someone who sees the chosen libraries
// and nothing else.
func (s *service) viewer(ctx context.Context) (auth.User, []int64, error) {
	list, err := s.shared(ctx)
	return auth.User{Role: auth.RoleGuest, AllLibraries: true}, list, err
}

func (s *service) uuid(ctx context.Context) (string, error) {
	id, err := settings.Get(ctx, s.DB, uuidKey, "")
	if err != nil || id != "" {
		return id, err
	}
	b := make([]byte, 16)
	rand.Read(b)
	id = fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	return id, settings.Set(ctx, s.DB, uuidKey, id)
}

func writeXML(w http.ResponseWriter, body string) error {
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	w.Header().Set("Ext", "")
	_, err := io.WriteString(w, xml.Header+body)
	return err
}

func (s *service) handleDevice(w http.ResponseWriter, r *http.Request) error {
	id, err := s.uuid(r.Context())
	if err != nil {
		return err
	}
	service := func(kind, name string) string {
		return `<service><serviceType>` + kind + `</serviceType><serviceId>urn:upnp-org:serviceId:` + name + `</serviceId>` +
			`<SCPDURL>/api/dlna/service.xml</SCPDURL><controlURL>/api/dlna/control</controlURL><eventSubURL>/api/dlna/control</eventSubURL></service>`
	}
	return writeXML(w, `<root xmlns="urn:schemas-upnp-org:device-1-0" xmlns:dlna="urn:schemas-dlna-org:device-1-0">`+
		`<specVersion><major>1</major><minor>0</minor></specVersion><device><deviceType>`+deviceType+`</deviceType>`+
		`<friendlyName>Video Plus</friendlyName><manufacturer>Video Plus</manufacturer><modelName>Video Plus</modelName>`+
		`<UDN>uuid:`+id+`</UDN><dlna:X_DLNADOC>DMS-1.50</dlna:X_DLNADOC><serviceList>`+
		service(directory, "ContentDirectory")+service(connections, "ConnectionManager")+`</serviceList></device></root>`)
}

func (s *service) handleService(w http.ResponseWriter, _ *http.Request) error {
	arg := func(name, dir, state string) string {
		return `<argument><name>` + name + `</name><direction>` + dir + `</direction><relatedStateVariable>` + state + `</relatedStateVariable></argument>`
	}
	state := func(name, kind string) string {
		return `<stateVariable sendEvents="no"><name>` + name + `</name><dataType>` + kind + `</dataType></stateVariable>`
	}
	return writeXML(w, `<scpd xmlns="urn:schemas-upnp-org:service-1-0"><specVersion><major>1</major><minor>0</minor></specVersion><actionList>`+
		`<action><name>Browse</name><argumentList>`+
		arg("ObjectID", "in", "A_ObjectID")+arg("BrowseFlag", "in", "A_String")+arg("Filter", "in", "A_String")+
		arg("StartingIndex", "in", "A_Number")+arg("RequestedCount", "in", "A_Number")+arg("SortCriteria", "in", "A_String")+
		arg("Result", "out", "A_String")+arg("NumberReturned", "out", "A_Number")+arg("TotalMatches", "out", "A_Number")+arg("UpdateID", "out", "A_Number")+
		`</argumentList></action></actionList><serviceStateTable>`+
		state("A_ObjectID", "string")+state("A_String", "string")+state("A_Number", "ui4")+`</serviceStateTable></scpd>`)
}

type browse struct {
	ObjectID       string
	BrowseFlag     string
	StartingIndex  int
	RequestedCount int
}

func (s *service) handleControl(w http.ResponseWriter, r *http.Request) error {
	var env struct {
		Body struct {
			Browse *browse `xml:"Browse"`
		} `xml:"Body"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil || xml.Unmarshal(raw, &env) != nil {
		return httpx.BadRequest("That request could not be read.")
	}
	action := strings.Trim(r.Header.Get("Soapaction"), `"`)
	respond := func(service, name, body string) error {
		return writeXML(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`+
			`<s:Body><u:`+name+`Response xmlns:u="`+service+`">`+body+`</u:`+name+`Response></s:Body></s:Envelope>`)
	}
	switch _, name, _ := strings.Cut(action, "#"); {
	case name == "GetProtocolInfo":
		return respond(connections, name, `<Source>http-get:*:video/mp4:*,http-get:*:video/x-matroska:*,http-get:*:audio/mpeg:*</Source><Sink></Sink>`)
	case name != "Browse" || env.Body.Browse == nil:
		return httpx.BadRequest("That request is not supported.")
	}
	b := *env.Body.Browse
	entries, total, err := s.browse(r.Context(), r.Host, b)
	if err != nil {
		return err
	}
	didl := `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/">` +
		strings.Join(entries, "") + `</DIDL-Lite>`
	return respond(directory, "Browse", `<Result>`+escape(didl)+`</Result><NumberReturned>`+strconv.Itoa(len(entries))+
		`</NumberReturned><TotalMatches>`+strconv.Itoa(total)+`</TotalMatches><UpdateID>1</UpdateID>`)
}

func escape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func folder(id, parent, title string) string {
	return `<container id="` + id + `" parentID="` + parent + `" restricted="1"><dc:title>` + escape(title) +
		`</dc:title><upnp:class>object.container.storageFolder</upnp:class></container>`
}

// browse lists object ids: 0 is the top, L<id> a library and I<id> an item.
func (s *service) browse(ctx context.Context, host string, b browse) ([]string, int, error) {
	viewer, libs, err := s.viewer(ctx)
	if err != nil {
		return nil, 0, err
	}
	if b.BrowseFlag == "BrowseMetadata" {
		return []string{folder(escape(b.ObjectID), "-1", "Video Plus")}, 1, nil
	}
	var out []string
	var ids []int64
	var query string
	var arg int64
	switch kind, n := b.ObjectID[:min(1, len(b.ObjectID))], ""; {
	case b.ObjectID == "0":
		for _, id := range libs {
			var name string
			if s.DB.QueryRowContext(ctx, `SELECT name FROM libraries WHERE id = ? AND owner_id IS NULL`, id).Scan(&name) == nil {
				out = append(out, folder("L"+strconv.FormatInt(id, 10), "0", name))
			}
		}
		return page(out, b), len(out), nil
	case kind == "L" || kind == "I":
		n = b.ObjectID[1:]
		if arg, err = strconv.ParseInt(n, 10, 64); err != nil {
			return nil, 0, httpx.NotFound("That was not found.")
		}
		query = `SELECT id FROM items WHERE library_id = ? AND parent_id IS NULL AND available = 1 ORDER BY sort_title, id`
		if kind == "I" {
			query = `SELECT id FROM items WHERE parent_id = ? AND available = 1 ORDER BY season, number, sort_title, id`
		}
	default:
		return nil, 0, httpx.NotFound("That was not found.")
	}
	rows, err := s.DB.QueryContext(ctx, query, arg)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	rows.Close()
	items, err := s.Library.Select(ctx, viewer, ids)
	if err != nil {
		return nil, 0, err
	}
	items = slices.DeleteFunc(items, func(i library.Item) bool { return !slices.Contains(libs, i.LibraryID) })
	total := len(items)
	for _, i := range page(items, b) {
		id := "I" + strconv.FormatInt(i.ID, 10)
		title := i.Title
		if i.Number != nil && i.Type == "episode" {
			title = fmt.Sprintf("%d. %s", *i.Number, title)
		}
		if !i.Playable {
			out = append(out, folder(id, b.ObjectID, title))
			continue
		}
		files, err := s.Library.Files(ctx, viewer, i.ID)
		if err != nil {
			return nil, 0, err
		}
		if len(files) == 0 {
			continue
		}
		mime, class := mimeOf(files[0].Name)
		if mime == "" {
			continue
		}
		out = append(out, `<item id="`+id+`" parentID="`+escape(b.ObjectID)+`" restricted="1"><dc:title>`+escape(title)+`</dc:title>`+
			`<upnp:class>`+class+`</upnp:class><res protocolInfo="http-get:*:`+mime+`:DLNA.ORG_OP=01" size="`+strconv.FormatInt(files[0].Size, 10)+`">`+
			escape("http://"+host+"/api/dlna/file/"+strconv.FormatInt(files[0].ID, 10))+`</res></item>`)
	}
	return out, total, nil
}

func page[T any](list []T, b browse) []T {
	from := min(max(b.StartingIndex, 0), len(list))
	to := len(list)
	if b.RequestedCount > 0 {
		to = min(from+b.RequestedCount, to)
	}
	return list[from:to]
}

var types = map[string]string{
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/mp4", ".mkv": "video/x-matroska", ".avi": "video/x-msvideo",
	".ts": "video/mp2t", ".m2ts": "video/mp2t", ".mpg": "video/mpeg", ".mpeg": "video/mpeg", ".webm": "video/webm", ".wmv": "video/x-ms-wmv",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".flac": "audio/flac",
}

func mimeOf(name string) (string, string) {
	mime := types[strings.ToLower(path.Ext(name))]
	if strings.HasPrefix(mime, "audio/") {
		return mime, "object.item.audioItem.musicTrack"
	}
	return mime, "object.item.videoItem"
}

func (s *service) handleFile(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	viewer, libs, err := s.viewer(r.Context())
	if err != nil {
		return err
	}
	f, err := s.Library.File(r.Context(), viewer, id)
	if err != nil {
		return err
	}
	var lib int64
	if err := s.DB.QueryRowContext(r.Context(), `SELECT library_id FROM files WHERE id = ?`, id).Scan(&lib); err != nil {
		return err
	}
	if !slices.Contains(libs, lib) {
		return httpx.NotFound("That was not found.")
	}
	body, info, err := s.Nodes.Open(r.Context(), *f.Location)
	if err != nil {
		return httpx.Unavailable("That file cannot be read right now.")
	}
	defer body.Close()
	mime, _ := mimeOf(f.Name)
	w.Header().Set("Content-Type", mime)
	w.Header().Set("transferMode.dlna.org", "Streaming")
	w.Header().Set("contentFeatures.dlna.org", "DLNA.ORG_OP=01")
	http.ServeContent(w, r, "", time.UnixMilli(info.Modified), body)
	return nil
}
