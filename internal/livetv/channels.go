package livetv

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Group is a set of channels, such as Sport.
type Group struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Channels int    `json:"channels"`
	Hidden   bool   `json:"hidden"`
	Kids     bool   `json:"kids"` // children and guests may watch
}

// Programme is one thing on one channel.
type Programme struct {
	ID          int64  `json:"id"`
	Start       int64  `json:"start"`
	Stop        int64  `json:"stop"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Season      int    `json:"season"` // 0 when unknown
	Episode     int    `json:"episode"`
	Repeat      bool   `json:"repeat"`
}

// Channel is one channel people can watch.
type Channel struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Number  string `json:"number"`
	GroupID int64  `json:"groupId"`
	Group   string `json:"group"`
	Logo    string `json:"logo"` // address of the picture, "" when there is none
	// Country and Languages are codes, such as "UK" and "eng", or empty.
	Country   string   `json:"country"`
	Languages []string `json:"languages"`
	// CatchupDays is how far back earlier programmes can be played, or 0.
	CatchupDays int        `json:"catchupDays"`
	Working     bool       `json:"working"` // false when every address failed lately
	Now         *Programme `json:"now"`
	Next        *Programme `json:"next"`

	// The rest is only for the editor.
	Hidden      bool   `json:"hidden"`
	Guide       string `json:"guide"` // the matched guide channel, "" when there is none
	GuideManual bool   `json:"guideManual"`
	Streams     int    `json:"streams"`

	guideID int64
}

// ChannelList is one page of channels.
type ChannelList struct {
	Channels []Channel `json:"channels"`
	Total    int       `json:"total"`
}

// Stream is one address that plays a channel.
type Stream struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Source   string `json:"source"`
	SourceID int64  `json:"sourceId"`
	Missing  bool   `json:"missing"` // the source no longer lists it
	Fails    int    `json:"fails"`
	Error    string `json:"error"`
	TriedAt  int64  `json:"triedAt"`
}

// ChannelDetail adds what the editor needs.
type ChannelDetail struct {
	Channel
	Addresses []Stream `json:"addresses"` // in the order they are tried
}

// ChannelInput changes the fields that are given.
type ChannelInput struct {
	Name    *string `json:"name"`
	Number  *string `json:"number"`
	Logo    *string `json:"logo"` // an address, or "" for none
	GroupID *int64  `json:"groupId"`
	Hidden  *bool   `json:"hidden"`
	// GuideID is a guide channel, 0 for no guide or -1 to match automatically.
	GuideID *int64 `json:"guideId"`
	// Streams is the order to try the channel's addresses in.
	Streams []int64 `json:"streams"`
}

// BulkInput changes many channels.
type BulkInput struct {
	IDs     []int64 `json:"ids"`
	Hidden  *bool   `json:"hidden"`
	GroupID *int64  `json:"groupId"`
	// From numbers the channels in the order of ids, beginning with it.
	From *int `json:"from"`
	// Match looks for the TV guide of each channel again, also where a person
	// chose one.
	Match bool `json:"match"`
	// SourceLogo takes the logo from the channel list again.
	SourceLogo bool `json:"sourceLogo"`
}

// GroupInput changes the fields that are given. A name that another group
// already has joins the two.
type GroupInput struct {
	Name   *string `json:"name"`
	Hidden *bool   `json:"hidden"`
	Kids   *bool   `json:"kids"`
}

// GroupsInput changes many groups, or all when ids is empty.
type GroupsInput struct {
	IDs    []int64 `json:"ids"`
	Hidden bool    `json:"hidden"`
}

// MoveInput puts something in front of another, or last when before is 0.
type MoveInput struct {
	Before int64 `json:"before"`
}

// SortInput puts a group's channels in order.
type SortInput struct {
	By string `json:"by"` // name or number
}

// MergeInput makes one channel from several.
type MergeInput struct {
	Keep  int64   `json:"keep"`
	Merge []int64 `json:"merge"`
}

// MergeAllInput joins many sets at once.
type MergeAllInput struct {
	Sets []MergeInput `json:"sets"`
}

// SplitInput takes an address out of a channel.
type SplitInput struct {
	StreamID int64 `json:"streamId"`
}

// GuideChannel is a channel in a TV guide, for choosing one by hand.
type GuideChannel struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	ExtID  string `json:"extId"`
	Source string `json:"source"`
}

func (s *service) routes() []httpx.Route {
	list := []httpx.Route{
		{Method: "GET", Path: "/api/livetv/groups", Access: httpx.User, Summary: "Channel groups. ?all=1 includes hidden ones, for admins", Resp: []Group{}, Handle: s.handleGroups},
		{Method: "PUT", Path: "/api/livetv/groups", Access: httpx.Admin, Summary: "Show or hide many groups", Req: GroupsInput{}, Handle: s.handleGroupsHidden},
		{Method: "PUT", Path: "/api/livetv/groups/{id}", Access: httpx.Admin, Summary: "Rename, hide or join a group, or allow it for children", Req: GroupInput{}, Handle: s.handleGroup},
		{Method: "POST", Path: "/api/livetv/groups/{id}/move", Access: httpx.Admin, Summary: "Change the order of groups", Req: MoveInput{}, Handle: s.handleMoveGroup},
		{Method: "POST", Path: "/api/livetv/groups/{id}/sort", Access: httpx.Admin, Summary: "Sort a group's channels", Req: SortInput{}, Handle: s.handleSort},
		{Method: "GET", Path: "/api/livetv/filters", Access: httpx.User, Summary: "Countries and languages to filter channels and the guide by, with ?country=, ?language= and ?only=guide or noguide", Resp: Filters{}, Handle: s.handleFilters},
		{Method: "GET", Path: "/api/livetv/channels", Access: httpx.User, Summary: "Channels with what is on. Filter with ?group= and ?q=. ?all=1 is for the editor", Resp: ChannelList{}, Handle: s.handleChannels},
		{Method: "GET", Path: "/api/livetv/channels/{id}", Access: httpx.User, Summary: "One channel", Resp: ChannelDetail{}, Handle: s.handleChannel},
		{Method: "PUT", Path: "/api/livetv/channels/{id}", Access: httpx.Admin, Summary: "Change a channel", Req: ChannelInput{}, Resp: ChannelDetail{}, Handle: s.handleEditChannel},
		{Method: "POST", Path: "/api/livetv/channels/{id}/move", Access: httpx.Admin, Summary: "Change the order of channels in a group", Req: MoveInput{}, Handle: s.handleMoveChannel},
		{Method: "POST", Path: "/api/livetv/channels/{id}/split", Access: httpx.Admin, Summary: "Make a separate channel from one of a channel's addresses", Req: SplitInput{}, Handle: s.handleSplit},
		{Method: "POST", Path: "/api/livetv/channels/bulk", Access: httpx.Admin, Summary: "Hide, move or number many channels, or find their guide and logo again", Req: BulkInput{}, Handle: s.handleBulk},
		{Method: "GET", Path: "/api/livetv/duplicates", Access: httpx.Admin, Summary: "Sets of visible channels that look the same", Resp: [][]Channel{}, Handle: s.handleDuplicates},
		{Method: "POST", Path: "/api/livetv/merge", Access: httpx.Admin, Summary: "Join duplicates. The others become fallbacks", Req: MergeAllInput{}, Handle: s.handleMerge},
		{Method: "GET", Path: "/api/livetv/guide", Access: httpx.User, Summary: "The TV guide from ?from= to ?to=, filtered like the channels", Resp: Guide{}, Handle: s.handleGuide},
		{Method: "GET", Path: "/api/livetv/guide/channels", Access: httpx.Admin, Summary: "Search the channels of all TV guides with ?q=", Resp: []GuideChannel{}, Handle: s.handleGuideChannels},
		{Method: "GET", Path: "/api/livetv/search", Access: httpx.User, Summary: "Search programmes with ?q=", Resp: []Listing{}, Handle: s.handleSearch},
		{Method: "GET", Path: "/api/livetv/logos/{id}", Access: httpx.User, Summary: "A channel's logo", Handle: s.handleLogo},

		{Method: "GET", Path: "/api/livetv/sources", Access: httpx.Admin, Summary: "Channel lists, tuners and guides", Resp: []Source{}, Handle: s.handleSources},
		{Method: "POST", Path: "/api/livetv/sources", Access: httpx.Admin, Summary: "Add a channel list, tuner or guide", Req: SourceInput{}, Resp: Source{}, Handle: s.handleAddSource},
		{Method: "PUT", Path: "/api/livetv/sources/{id}", Access: httpx.Admin, Summary: "Change a source", Req: SourceInput{}, Handle: s.handleSource},
		{Method: "PUT", Path: "/api/livetv/sources/{id}/file", Access: httpx.Admin, Summary: "Upload the M3U file of a source. The body is the file", Handle: s.handleUpload},
		{Method: "DELETE", Path: "/api/livetv/sources/{id}", Access: httpx.Admin, Summary: "Remove a source and the channels only it has", Handle: s.handleRemoveSource},
		{Method: "POST", Path: "/api/livetv/sources/{id}/refresh", Access: httpx.Admin, Summary: "Read a source again now", Handle: s.handleRefresh},
		{Method: "POST", Path: "/api/livetv/sources/{id}/check", Access: httpx.Admin, Summary: "Look for channels that do not work", Handle: s.handleCheck},
		{Method: "DELETE", Path: "/api/livetv/sources/{id}/check", Access: httpx.Admin, Summary: "Stop looking", Handle: s.handleStopCheck},
		{Method: "GET", Path: "/api/livetv/tuners", Access: httpx.Admin, Summary: "Find HDHomeRun tuners on this network", Resp: []Tuner{}, Handle: s.handleTuners},

		{Method: "POST", Path: "/api/livetv/channels/{id}/play", Access: httpx.User, Summary: "Start watching a channel", Req: PlayInput{}, Resp: Play{}, Handle: s.handlePlay},
		{Method: "GET", Path: "/api/livetv/play/{session}/{file}", Access: httpx.User, Summary: "Part of a stream", Handle: s.handleSegment},
		{Method: "DELETE", Path: "/api/livetv/play/{session}", Access: httpx.User, Summary: "Stop watching", Handle: s.handleStop},
	}
	return append(append(list, s.recordingRoutes()...), s.shareRoutes()...)
}

// all reports whether an admin asked for hidden things too.
func all(r *http.Request) bool {
	return r.URL.Query().Get("all") == "1" && auth.From(r.Context()).Admin()
}

func (s *service) handleGroups(w http.ResponseWriter, r *http.Request) error {
	s.firstLoad(r.Context())
	where := visible(auth.From(r.Context()))
	if all(r) {
		where = "1"
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT g.id, g.name, g.hidden, g.kids, count(*) FROM livetv_groups g JOIN livetv_channels c ON c.group_id = g.id
		WHERE `+where+` GROUP BY g.id ORDER BY g.position, g.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.Hidden, &g.Kids, &g.Channels); err != nil {
			return err
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// edited answers an admin's change and brings the guide up to date.
func (s *service) edited(w http.ResponseWriter, r *http.Request, guide bool) error {
	if guide {
		if err := s.queueGuides(r.Context()); err != nil {
			return err
		}
	}
	s.changed("channels")
	return httpx.NoContent(w)
}

func marks(ids []int64) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","), args
}

const maxBulk = 5000

func (s *service) handleGroupsHidden(w http.ResponseWriter, r *http.Request) error {
	var in GroupsInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if len(in.IDs) > maxBulk {
		return httpx.BadRequest("Change at most %d groups at a time.", maxBulk)
	}
	q, args := `UPDATE livetv_groups SET hidden = ?`, []any{in.Hidden}
	if len(in.IDs) > 0 {
		m, ids := marks(in.IDs)
		q, args = q+` WHERE id IN (`+m+`)`, append(args, ids...)
	}
	if _, err := s.db.ExecContext(r.Context(), q, args...); err != nil {
		return err
	}
	return s.edited(w, r, !in.Hidden)
}

func (s *service) handleGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in GroupInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM livetv_groups WHERE id = ?`, id).Scan(&name); err != nil {
			return err
		}
		if in.Hidden != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_groups SET hidden = ? WHERE id = ?`, *in.Hidden, id); err != nil {
				return err
			}
		}
		if in.Kids != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_groups SET kids = ? WHERE id = ?`, *in.Kids, id); err != nil {
				return err
			}
		}
		if in.Name == nil || strings.TrimSpace(*in.Name) == name {
			return nil
		}
		name = strings.TrimSpace(clean(*in.Name))
		if name == "" {
			return httpx.BadRequest("Give the group a name.")
		}
		var other int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM livetv_groups WHERE name = ? COLLATE NOCASE AND id <> ?`, name, id).Scan(&other)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.ExecContext(ctx, `UPDATE livetv_groups SET name = ? WHERE id = ?`, name, id)
			return err
		}
		if err != nil {
			return err
		}
		for _, q := range []string{
			`UPDATE livetv_channels SET group_id = ?1, position = position + (SELECT coalesce(max(position), 0) FROM livetv_channels WHERE group_id = ?1) WHERE group_id = ?2`,
			`UPDATE livetv_group_names SET group_id = ?1 WHERE group_id = ?2`,
			`INSERT OR IGNORE INTO livetv_link_groups (link_id, group_id) SELECT link_id, ?1 FROM livetv_link_groups WHERE group_id = ?2`,
			`DELETE FROM livetv_groups WHERE id = ?2 AND ?1 > 0`,
		} {
			if _, err := tx.ExecContext(ctx, q, other, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.edited(w, r, in.Hidden != nil && !*in.Hidden)
}

// move changes the order of a table's rows within a scope.
func move(ctx context.Context, tx *sql.Tx, table, scope string, arg any, id, before int64) error {
	if before == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET position = (SELECT max(position) + 1 FROM `+table+` WHERE `+scope+`) WHERE id = ?`, arg, id); err != nil {
			return err
		}
	} else {
		var at float64
		if err := tx.QueryRowContext(ctx, `SELECT position FROM `+table+` WHERE id = ? AND `+scope, before, arg).Scan(&at); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET position = ? WHERE id = ?`, at-0.5, id); err != nil {
			return err
		}
	}
	// Whole numbers again, so there is always room in between.
	_, err := tx.ExecContext(ctx, `UPDATE `+table+` SET position = o.n FROM (SELECT id AS i, row_number() OVER (ORDER BY position, id) AS n FROM `+table+` WHERE `+scope+`) o WHERE o.i = `+table+`.id`, arg)
	return err
}

func (s *service) moveRow(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tx *sql.Tx, id, before int64) error) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in MoveInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Before != id {
		if err := db.Tx(r.Context(), s.db, func(tx *sql.Tx) error { return fn(r.Context(), tx, id, in.Before) }); err != nil {
			return err
		}
	}
	return s.edited(w, r, false)
}

func (s *service) handleMoveGroup(w http.ResponseWriter, r *http.Request) error {
	return s.moveRow(w, r, func(ctx context.Context, tx *sql.Tx, id, before int64) error {
		return move(ctx, tx, "livetv_groups", "0 = ?", 0, id, before)
	})
}

func (s *service) handleMoveChannel(w http.ResponseWriter, r *http.Request) error {
	return s.moveRow(w, r, func(ctx context.Context, tx *sql.Tx, id, before int64) error {
		var group int64
		if err := tx.QueryRowContext(ctx, `SELECT group_id FROM livetv_channels WHERE id = ?`, id).Scan(&group); err != nil {
			return err
		}
		return move(ctx, tx, "livetv_channels", "group_id = ?", group, id, before)
	})
}

// numberLess puts 5.2 before 5.10, as aerial channels are numbered.
func numberLess(a, b string) bool {
	part := func(s string) (int, int) {
		x, y, _ := strings.Cut(s, ".")
		m, err := strconv.Atoi(x)
		if err != nil {
			m = 1 << 30
		}
		n, _ := strconv.Atoi(y)
		return m, n
	}
	am, an := part(a)
	bm, bn := part(b)
	return am < bm || am == bm && an < bn
}

func (s *service) handleSort(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in SortInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, name, number FROM livetv_channels WHERE group_id = ? ORDER BY position, id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		var list []Channel
		for rows.Next() {
			var c Channel
			if err := rows.Scan(&c.ID, &c.Name, &c.Number); err != nil {
				return err
			}
			list = append(list, c)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		sort.SliceStable(list, func(i, j int) bool {
			if in.By == "number" {
				return numberLess(list[i].Number, list[j].Number)
			}
			return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
		})
		for i, c := range list {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET position = ? WHERE id = ?`, i+1, c.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.edited(w, r, false)
}

const channelColumns = `c.id, c.name, c.number, c.group_id, g.name, c.logo, c.hidden, coalesce(c.guide_id, 0), c.guide_manual,
	coalesce((SELECT max(t.catchup_days) FROM livetv_streams t WHERE t.channel_id = c.id AND t.missing_at = 0), 0),
	EXISTS (SELECT 1 FROM livetv_streams t WHERE t.channel_id = c.id AND t.missing_at = 0 AND t.fails < 2),
	c.country, c.languages,
	(SELECT count(*) FROM livetv_streams t WHERE t.channel_id = c.id),
	coalesce((SELECT x.names FROM livetv_guide_channels x WHERE x.id = c.guide_id), '')`

const channelTables = `livetv_channels c JOIN livetv_groups g ON g.id = c.group_id`

// channels runs a query over channels and adds what is on now.
func (s *service) channels(ctx context.Context, tail string, args ...any) ([]Channel, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+channelColumns+` FROM `+channelTables+` WHERE `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Channel{}
	for rows.Next() {
		var c Channel
		var logo, languages string
		if err := rows.Scan(&c.ID, &c.Name, &c.Number, &c.GroupID, &c.Group, &logo, &c.Hidden, &c.guideID, &c.GuideManual, &c.CatchupDays, &c.Working, &c.Country, &languages, &c.Streams, &c.Guide); err != nil {
			return nil, err
		}
		c.Languages = strings.FieldsFunc(languages, func(r rune) bool { return r == ',' })
		if c.Guide, _, _ = strings.Cut(c.Guide, "\n"); c.Guide == "" && c.guideID != 0 {
			c.Guide = "Unnamed"
		}
		if strings.HasPrefix(logo, "http://") || strings.HasPrefix(logo, "https://") {
			c.Logo = fmt.Sprintf("/api/livetv/logos/%d?v=%s", c.ID, version(logo))
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func version(v string) string {
	h := fnv.New32a()
	h.Write([]byte(v))
	return fmt.Sprintf("%08x", h.Sum32())
}

const programmeColumns = `p.id, p.start, p.stop, p.title, p.subtitle, p.description, p.category, p.season, p.episode, p.repeat`

func (p *Programme) fields() []any {
	return []any{&p.ID, &p.Start, &p.Stop, &p.Title, &p.Subtitle, &p.Description, &p.Category, &p.Season, &p.Episode, &p.Repeat}
}

// programmes returns what is on between two times, by guide channel.
func (s *service) programmes(ctx context.Context, list []Channel, from, to int64) (map[int64][]Programme, error) {
	var ids []int64
	for _, c := range list {
		if c.guideID != 0 && !slices.Contains(ids, c.guideID) {
			ids = append(ids, c.guideID)
		}
	}
	out := map[int64][]Programme{}
	if len(ids) == 0 {
		return out, nil
	}
	m, args := marks(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT p.guide_id, `+programmeColumns+` FROM livetv_programmes p WHERE p.guide_id IN (`+m+`) AND p.start < ? AND p.start > ? AND p.stop > ? ORDER BY p.guide_id, p.start`,
		append(args, to, from-24*3600_000, from)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Programme
		var guide int64
		if err := rows.Scan(append([]any{&guide}, p.fields()...)...); err != nil {
			return nil, err
		}
		out[guide] = append(out[guide], p)
	}
	return out, rows.Err()
}

func (s *service) addNow(ctx context.Context, list []Channel) error {
	now := db.Now()
	on, err := s.programmes(ctx, list, now, now+12*3600_000)
	if err != nil {
		return err
	}
	for i := range list {
		p := on[list[i].guideID]
		if len(p) > 0 && p[0].Start <= now {
			list[i].Now, p = &p[0], p[1:]
		}
		if len(p) > 0 {
			list[i].Next = &p[0]
		}
	}
	return nil
}

func like(text string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(text) + "%"
}

// filter reads the parts of a request that choose channels.
func filter(r *http.Request) (string, []any) {
	q := r.URL.Query()
	where, args := visible(auth.From(r.Context())), []any{}
	if all(r) {
		where = "1"
	}
	if id := httpx.QueryInt(r, "group", 0, 0, 1<<30); id > 0 {
		where, args = where+" AND c.group_id = ?", append(args, id)
	}
	if t := strings.TrimSpace(q.Get("q")); t != "" {
		where, args = where+` AND (c.name LIKE ? ESCAPE '\' OR c.number = ?)`, append(args, like(t), t)
	}
	if c := strings.TrimSpace(q.Get("country")); c != "" {
		where, args = where+" AND c.country = ?", append(args, strings.ToUpper(c))
	}
	if l := strings.TrimSpace(q.Get("language")); l != "" {
		where, args = where+` AND c.languages LIKE ? ESCAPE '\'`, append(args, like(","+strings.ToLower(l)+","))
	}
	switch q.Get("only") {
	case "guide":
		where += ` AND c.guide_id IS NOT NULL`
	case "dead":
		where += ` AND NOT EXISTS (SELECT 1 FROM livetv_streams t WHERE t.channel_id = c.id AND t.missing_at = 0 AND t.fails < 2)`
	case "noguide":
		where += ` AND c.guide_id IS NULL`
	case "nologo":
		where += ` AND c.logo = ''`
	case "hidden":
		where += ` AND c.hidden = 1`
	case "manual":
		where += ` AND c.guide_manual = 1`
	}
	return where, args
}

const channelOrder = ` ORDER BY g.position, g.id, c.position, c.id`

// Facet is one choice of a filter and how many channels it has.
type Facet struct {
	Code     string `json:"code"`
	Channels int    `json:"channels"`
}

// Filters are the choices there are to filter channels by.
type Filters struct {
	Countries []Facet `json:"countries"`
	Languages []Facet `json:"languages"`
	Guide     int     `json:"guide"`   // channels with a TV guide
	NoGuide   int     `json:"noGuide"` // channels without
}

func (s *service) handleFilters(w http.ResponseWriter, r *http.Request) error {
	s.firstLoad(r.Context())
	rows, err := s.db.QueryContext(r.Context(), `SELECT c.country, c.languages, c.guide_id IS NOT NULL, count(*) FROM `+channelTables+`
		WHERE `+visible(auth.From(r.Context()))+` GROUP BY 1, 2, 3`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := Filters{}
	countries, languages := map[string]int{}, map[string]int{}
	for rows.Next() {
		var country, list string
		var guide bool
		var n int
		if err := rows.Scan(&country, &list, &guide, &n); err != nil {
			return err
		}
		if guide {
			out.Guide += n
		} else {
			out.NoGuide += n
		}
		if country != "" {
			countries[country] += n
		}
		for l := range strings.SplitSeq(list, ",") {
			if l != "" {
				languages[l] += n
			}
		}
	}
	facets := func(m map[string]int) []Facet {
		list := []Facet{}
		for code, n := range m {
			list = append(list, Facet{code, n})
		}
		slices.SortFunc(list, func(a, b Facet) int { return cmp.Or(b.Channels-a.Channels, strings.Compare(a.Code, b.Code)) })
		return list
	}
	out.Countries, out.Languages = facets(countries), facets(languages)
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) page(r *http.Request, size int) (ChannelList, error) {
	where, args := filter(r)
	var out ChannelList
	if err := s.db.QueryRowContext(r.Context(), `SELECT count(*) FROM `+channelTables+` WHERE `+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	var err error
	out.Channels, err = s.channels(r.Context(), where+channelOrder+` LIMIT ? OFFSET ?`, append(args, httpx.QueryInt(r, "limit", size, 1, 200), httpx.QueryInt(r, "offset", 0, 0, 1<<30))...)
	return out, err
}

func (s *service) handleChannels(w http.ResponseWriter, r *http.Request) error {
	s.firstLoad(r.Context())
	out, err := s.page(r, 100)
	if err != nil {
		return err
	}
	if err := s.addNow(r.Context(), out.Channels); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// channel finds a channel the person may watch. Admins also see hidden ones.
func (s *service) channel(ctx context.Context, u auth.User, id int64) (Channel, error) {
	where := visible(u)
	if u.Admin() {
		where = "1"
	}
	list, err := s.channels(ctx, `c.id = ? AND `+where, id)
	if err != nil {
		return Channel{}, err
	}
	if len(list) == 0 {
		return Channel{}, httpx.NotFound("That channel was not found.")
	}
	return list[0], nil
}

func (s *service) handleChannel(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	return s.sendChannel(w, r, id)
}

func (s *service) sendChannel(w http.ResponseWriter, r *http.Request, id int64) error {
	ctx, u := r.Context(), auth.From(r.Context())
	c, err := s.channel(ctx, u, id)
	if err != nil {
		return err
	}
	one := []Channel{c}
	if err := s.addNow(ctx, one); err != nil {
		return err
	}
	out := ChannelDetail{Channel: one[0], Addresses: []Stream{}}
	if !u.Admin() {
		return httpx.JSON(w, out)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.name, x.name, x.id, t.missing_at > 0, t.fails, t.error, t.tried_at FROM livetv_streams t JOIN livetv_sources x ON x.id = t.source_id
		WHERE t.channel_id = ? ORDER BY t.position, t.id`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a Stream
		if err := rows.Scan(&a.ID, &a.Name, &a.Source, &a.SourceID, &a.Missing, &a.Fails, &a.Error, &a.TriedAt); err != nil {
			return err
		}
		out.Addresses = append(out.Addresses, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleEditChannel(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in ChannelInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	set, args := []string{}, []any{}
	put := func(column string, v any) { set, args = append(set, column+" = ?"), append(args, v) }
	if in.Name != nil {
		n := strings.TrimSpace(clean(*in.Name))
		if n == "" {
			return httpx.BadRequest("Give the channel a name.")
		}
		put("name", n)
	}
	if in.Number != nil {
		n := strings.TrimSpace(*in.Number)
		if _, err := strconv.ParseFloat(n, 64); err != nil || strings.ContainsAny(n, "eE+-xX") {
			return httpx.BadRequest("Enter a channel number, such as 12 or 5.1.")
		}
		put("number", n)
	}
	if in.Logo != nil {
		l := strings.TrimSpace(*in.Logo)
		if l != "" && !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") {
			return httpx.BadRequest("Enter the web address of a picture.")
		}
		put("logo", l)
	}
	if in.Hidden != nil {
		put("hidden", *in.Hidden)
	}
	if in.GroupID != nil {
		put("group_id", *in.GroupID)
	}
	if in.GuideID != nil {
		put("guide_manual", *in.GuideID >= 0)
		if *in.GuideID > 0 {
			put("guide_id", *in.GuideID)
		} else if *in.GuideID == 0 {
			put("guide_id", nil)
		}
	}
	ctx := r.Context()
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, x := range []struct {
			id    *int64
			table string
		}{{in.GroupID, "livetv_groups"}, {in.GuideID, "livetv_guide_channels"}} {
			if x.id == nil || *x.id <= 0 {
				continue
			}
			if err := tx.QueryRowContext(ctx, `SELECT id FROM `+x.table+` WHERE id = ?`, *x.id).Scan(new(int64)); err != nil {
				return err
			}
		}
		if len(set) > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET `+strings.Join(set, ", ")+` WHERE id = ?`, append(args, id)...); err != nil {
				return err
			}
		}
		for i, stream := range in.Streams {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_streams SET position = ? WHERE id = ? AND channel_id = ?`, i, stream, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if in.GuideID != nil && *in.GuideID < 0 {
		if err := s.match(ctx); err != nil {
			return err
		}
	}
	if in.GuideID != nil || in.Hidden != nil && !*in.Hidden {
		if err := s.queueGuides(ctx); err != nil {
			return err
		}
	}
	s.changed("channels")
	return s.sendChannel(w, r, id)
}

func (s *service) handleBulk(w http.ResponseWriter, r *http.Request) error {
	var in BulkInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if len(in.IDs) == 0 || len(in.IDs) > maxBulk {
		return httpx.BadRequest("Choose between 1 and %d channels.", maxBulk)
	}
	if in.From != nil && (*in.From < 1 || *in.From > 1_000_000) {
		return httpx.BadRequest("Start numbering from 1 or higher.")
	}
	ctx := r.Context()
	m, ids := marks(in.IDs)
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if in.Hidden != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET hidden = ? WHERE id IN (`+m+`)`, append([]any{*in.Hidden}, ids...)...); err != nil {
				return err
			}
		}
		if in.GroupID != nil {
			if err := tx.QueryRowContext(ctx, `SELECT id FROM livetv_groups WHERE id = ?`, *in.GroupID).Scan(new(int64)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET group_id = ? WHERE id IN (`+m+`)`, append([]any{*in.GroupID}, ids...)...); err != nil {
				return err
			}
		}
		if in.From != nil {
			for i, id := range in.IDs {
				if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET number = ? WHERE id = ?`, strconv.Itoa(*in.From+i), id); err != nil {
					return err
				}
			}
		}
		if in.Match {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET guide_id = NULL, guide_manual = 0 WHERE id IN (`+m+`)`, ids...); err != nil {
				return err
			}
		}
		if in.SourceLogo {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET logo = coalesce((SELECT t.logo FROM livetv_streams t WHERE t.channel_id = livetv_channels.id AND t.logo <> '' ORDER BY t.position, t.id LIMIT 1), logo) WHERE id IN (`+m+`)`, ids...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if in.Match {
		if err := s.match(ctx); err != nil {
			return err
		}
	}
	return s.edited(w, r, true)
}

// quality ranks a name, so the best version of a channel is tried first.
func quality(name string) int {
	n := strings.ToLower(name)
	for i, set := range [][]string{{"4k", "uhd", "2160"}, {"fhd", "1080"}, {"hd", "720"}} {
		for _, w := range set {
			if strings.Contains(n, w) {
				return 3 - i
			}
		}
	}
	return 0
}

const maxDuplicates = 300

func (s *service) handleDuplicates(w http.ResponseWriter, r *http.Request) error {
	list, err := s.channels(r.Context(), visible(auth.From(r.Context()))+channelOrder)
	if err != nil {
		return err
	}
	// Names without a country go with the one country that has the same name.
	countries := map[string]string{}
	for _, c := range list {
		if k, country := normal(c.Name); country != "" {
			if old, ok := countries[k]; ok && old != country {
				country = ""
			}
			countries[k] = country
		}
	}
	sets, order := map[string][]Channel{}, []string{}
	for _, c := range list {
		k, country := normal(c.Name)
		if k == "" {
			continue
		}
		if country == "" {
			country = countries[k]
		}
		k = country + ":" + k
		if sets[k] == nil {
			order = append(order, k)
		}
		sets[k] = append(sets[k], c)
	}
	out := [][]Channel{}
	for _, k := range order {
		if set := sets[k]; len(set) > 1 && len(out) < maxDuplicates {
			sort.SliceStable(set, func(i, j int) bool { return quality(set[i].Name) > quality(set[j].Name) })
			out = append(out, set)
		}
	}
	return httpx.JSON(w, out)
}

func (s *service) handleMerge(w http.ResponseWriter, r *http.Request) error {
	var in MergeAllInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, set := range in.Sets {
			if err := merge(ctx, tx, set); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return s.edited(w, r, false)
}

func merge(ctx context.Context, tx *sql.Tx, set MergeInput) error {
	if len(set.Merge) == 0 || len(set.Merge) > 100 || slices.Contains(set.Merge, set.Keep) {
		return httpx.BadRequest("Choose the channel to keep and the ones to join to it.")
	}
	if err := tx.QueryRowContext(ctx, `SELECT id FROM livetv_channels WHERE id = ?`, set.Keep).Scan(new(int64)); err != nil {
		return err
	}
	for _, id := range set.Merge {
		for _, q := range []string{
			// The kept channel's addresses stay first.
			`UPDATE livetv_streams SET channel_id = ?1, position = 1 + position + (SELECT coalesce(max(position), 0) FROM livetv_streams WHERE channel_id = ?1) WHERE channel_id = ?2`,
			`UPDATE livetv_channels SET guide_id = coalesce(guide_id, (SELECT guide_id FROM livetv_channels WHERE id = ?2)),
				logo = CASE logo WHEN '' THEN (SELECT logo FROM livetv_channels WHERE id = ?2) ELSE logo END WHERE id = ?1`,
			`UPDATE livetv_recordings SET channel_id = ?1 WHERE channel_id = ?2`,
			`UPDATE livetv_rules SET channel_id = ?1 WHERE channel_id = ?2`,
			`INSERT OR IGNORE INTO livetv_link_channels (link_id, channel_id) SELECT link_id, ?1 FROM livetv_link_channels WHERE channel_id = ?2`,
			`DELETE FROM livetv_channels WHERE id = ?2 AND ?1 > 0`,
		} {
			if _, err := tx.ExecContext(ctx, q, set.Keep, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *service) handleSplit(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in SplitInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM livetv_streams WHERE channel_id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n < 2 {
			return httpx.BadRequest("This channel has only one address.")
		}
		var made int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO livetv_channels (group_id, name, number, logo, position)
			SELECT c.group_id, t.name, (SELECT max(CAST(number AS INTEGER)) + 1 FROM livetv_channels), t.logo, c.position + 0.5
			FROM livetv_streams t JOIN livetv_channels c ON c.id = t.channel_id WHERE t.id = ? AND t.channel_id = ? RETURNING id`, in.StreamID, id).Scan(&made); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE livetv_streams SET channel_id = ?, position = 0 WHERE id = ?`, made, in.StreamID)
		return err
	}); err != nil {
		return err
	}
	if err := s.match(ctx); err != nil {
		return err
	}
	return s.edited(w, r, true)
}

// Row is one channel's part of the guide.
type Row struct {
	Channel    Channel     `json:"channel"`
	Programmes []Programme `json:"programmes"`
}

// Guide is one page of the TV guide.
type Guide struct {
	Rows  []Row `json:"rows"`
	Total int   `json:"total"` // channels
}

func (s *service) handleGuide(w http.ResponseWriter, r *http.Request) error {
	number := func(name string, def int64) int64 {
		if n, err := strconv.ParseInt(r.URL.Query().Get(name), 10, 64); err == nil {
			return n
		}
		return def
	}
	from := number("from", db.Now())
	to := min(number("to", from+6*3600_000), from+48*3600_000)
	s.firstLoad(r.Context())
	list, err := s.page(r, 50)
	if err != nil {
		return err
	}
	on, err := s.programmes(r.Context(), list.Channels, from, to)
	if err != nil {
		return err
	}
	out := Guide{Rows: []Row{}, Total: list.Total}
	for _, c := range list.Channels {
		p := on[c.guideID]
		if p == nil {
			p = []Programme{}
		}
		out.Rows = append(out.Rows, Row{c, p})
	}
	return httpx.JSON(w, out)
}

func (s *service) handleGuideChannels(w http.ResponseWriter, r *http.Request) error {
	q := like(strings.TrimSpace(r.URL.Query().Get("q")))
	rows, err := s.db.QueryContext(r.Context(), `SELECT x.id, x.names, x.ext_id, s.name FROM livetv_guide_channels x JOIN livetv_sources s ON s.id = x.source_id
		WHERE x.names LIKE ? ESCAPE '\' OR x.ext_id LIKE ? ESCAPE '\' ORDER BY length(x.names), x.names LIMIT 50`, q, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []GuideChannel{}
	for rows.Next() {
		var g GuideChannel
		if err := rows.Scan(&g.ID, &g.Name, &g.ExtID, &g.Source); err != nil {
			return err
		}
		g.Name, _, _ = strings.Cut(g.Name, "\n")
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// Listing is a programme with its channel.
type Listing struct {
	Programme
	ChannelID int64  `json:"channelId"`
	Channel   string `json:"channel"`
}

func (s *service) handleSearch(w http.ResponseWriter, r *http.Request) error {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return httpx.JSON(w, []Listing{})
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT c.id, c.name, `+programmeColumns+` FROM livetv_programmes p JOIN livetv_channels c ON c.guide_id = p.guide_id JOIN livetv_groups g ON g.id = c.group_id
		WHERE p.stop > ? AND p.title LIKE ? ESCAPE '\' AND `+visible(auth.From(r.Context()))+` ORDER BY p.start LIMIT 100`, db.Now(), like(q))
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Listing{}
	for rows.Next() {
		var l Listing
		if err := rows.Scan(append([]any{&l.ChannelID, &l.Channel}, l.fields()...)...); err != nil {
			return err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}
