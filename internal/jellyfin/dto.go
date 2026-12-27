package jellyfin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
)

const ticks = 10_000 // per millisecond

// Item is Jellyfin's BaseItemDto, with only the fields we can fill.
type Item struct {
	Name                    string
	OriginalTitle           string `json:",omitempty"`
	ServerId                string
	Id                      string
	Etag                    string `json:",omitempty"`
	DateCreated             string `json:",omitempty"`
	CanDelete               bool
	CanDownload             bool
	SortName                string            `json:",omitempty"`
	PremiereDate            string            `json:",omitempty"`
	OfficialRating          string            `json:",omitempty"`
	Overview                string            `json:",omitempty"`
	Genres                  []string          `json:",omitempty"`
	GenreItems              []Named           `json:",omitempty"`
	Studios                 []Named           `json:",omitempty"`
	Tags                    []string          `json:",omitempty"`
	People                  []Person          `json:",omitempty"`
	ProviderIds             map[string]string `json:",omitempty"`
	RunTimeTicks            int64             `json:",omitempty"`
	ProductionYear          int               `json:",omitempty"`
	IndexNumber             *int              `json:",omitempty"`
	ParentIndexNumber       *int              `json:",omitempty"`
	IsFolder                bool
	ParentId                string `json:",omitempty"`
	Type                    string
	CollectionType          string `json:",omitempty"`
	SeriesName              string `json:",omitempty"`
	SeriesId                string `json:",omitempty"`
	SeasonId                string `json:",omitempty"`
	SeasonName              string `json:",omitempty"`
	SeriesPrimaryImageTag   string `json:",omitempty"`
	UserData                *UserData
	ChildCount              int  `json:",omitempty"`
	RecursiveItemCount      int  `json:",omitempty"`
	HasSubtitles            bool `json:",omitempty"`
	ImageTags               map[string]string
	BackdropImageTags       []string
	ParentBackdropItemId    string   `json:",omitempty"`
	ParentBackdropImageTags []string `json:",omitempty"`
	PrimaryImageAspectRatio float64  `json:",omitempty"`
	LocationType            string
	MediaType               string
	VideoType               string        `json:",omitempty"`
	Container               string        `json:",omitempty"`
	Width                   int           `json:",omitempty"`
	Height                  int           `json:",omitempty"`
	MediaSources            []MediaSource `json:",omitempty"`
	MediaStreams            []MediaStream `json:",omitempty"`
	Chapters                []Chapter     `json:",omitempty"`
	DisplayPreferencesId    string        `json:",omitempty"`
}

type Named struct{ Name, Id string }

type Person struct {
	Name, Id, Role, Type string
}

type Chapter struct {
	StartPositionTicks int64
	Name               string
	ImageDateModified  string
}

type UserData struct {
	PlayedPercentage      *float64 `json:",omitempty"`
	UnplayedItemCount     *int     `json:",omitempty"`
	PlaybackPositionTicks int64
	PlayCount             int
	IsFavorite            bool
	LastPlayedDate        string `json:",omitempty"`
	Played                bool
	Key                   string
	ItemId                string
}

type MediaSource struct {
	Protocol                            string
	Id                                  string
	Path                                string
	Type                                string
	Container                           string
	Size                                int64
	Name                                string
	ETag                                string
	IsRemote                            bool
	RunTimeTicks                        int64
	ReadAtNativeFramerate               bool
	IgnoreDts                           bool
	IgnoreIndex                         bool
	GenPtsInput                         bool
	SupportsTranscoding                 bool
	SupportsDirectStream                bool
	SupportsDirectPlay                  bool
	IsInfiniteStream                    bool
	UseMostCompatibleTranscodingProfile bool
	RequiresOpening                     bool
	RequiresClosing                     bool
	RequiresLooping                     bool
	SupportsProbing                     bool
	VideoType                           string
	MediaStreams                        []MediaStream
	MediaAttachments                    []any
	Formats                             []string
	Bitrate                             int64 `json:",omitempty"`
	RequiredHttpHeaders                 map[string]string
	TranscodingUrl                      string `json:",omitempty"`
	TranscodingSubProtocol              string
	TranscodingContainer                string `json:",omitempty"`
	DefaultAudioStreamIndex             *int   `json:",omitempty"`
	DefaultSubtitleStreamIndex          *int   `json:",omitempty"`
	HasSegments                         bool

	file library.MediaFile
}

type MediaStream struct {
	Codec                  string `json:",omitempty"`
	Language               string `json:",omitempty"`
	Title                  string `json:",omitempty"`
	DisplayTitle           string `json:",omitempty"`
	VideoRange             string
	VideoRangeType         string
	AudioSpatialFormat     string
	IsInterlaced           bool
	ChannelLayout          string `json:",omitempty"`
	BitRate                int64  `json:",omitempty"`
	BitDepth               int    `json:",omitempty"`
	Channels               int    `json:",omitempty"`
	IsDefault              bool
	IsForced               bool
	IsHearingImpaired      bool
	IsOriginal             bool
	Height                 int     `json:",omitempty"`
	Width                  int     `json:",omitempty"`
	AverageFrameRate       float64 `json:",omitempty"`
	RealFrameRate          float64 `json:",omitempty"`
	Profile                string  `json:",omitempty"`
	Type                   string
	AspectRatio            string `json:",omitempty"`
	Index                  int
	IsExternal             bool
	DeliveryMethod         string `json:",omitempty"`
	DeliveryUrl            string `json:",omitempty"`
	IsExternalUrl          *bool  `json:",omitempty"`
	IsTextSubtitleStream   bool
	SupportsExternalStream bool
}

func stamp(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.0000000Z") }

// row is an item with everything its Item needs from the shared tables.
type row struct {
	id, lib                       int64
	kind, title, sort             string
	year                          int
	season, number                *int
	released, overview, rating    string
	duration                      int64
	playable                      bool
	added                         int64
	parent, grand                 sql.NullInt64
	parentTitle, grandTitle       sql.NullString
	position, length              int64
	completed                     bool
	plays                         int
	played                        sql.NullInt64
	favorite                      bool
	poster, backdrop              string
	showBackdrop                  string
	children, episodes, unwatched int
}

// The first argument is always the user. Shows are two levels above episodes.
// The + and CROSS JOIN make SQLite look items up by parent. Otherwise it may
// read every episode for every show, which takes seconds in a large library.
const (
	below = `(SELECT count(*) FROM items e LEFT JOIN progress q ON q.item_id = e.id AND q.user_id = ?1
			WHERE e.parent_id = i.id AND +e.playable = 1 AND +e.available = 1 %[1]s)
		+ (SELECT count(*) FROM items s CROSS JOIN items e ON e.parent_id = s.id LEFT JOIN progress q ON q.item_id = e.id AND q.user_id = ?1
			WHERE s.parent_id = i.id AND +e.playable = 1 AND +e.available = 1 %[1]s)`
	picture = `coalesce((SELECT node_id || root || rel FROM item_images WHERE item_id = %s AND kind = '%s'), '')`
)

var (
	unwatched = fmt.Sprintf(below, "AND coalesce(q.completed, 0) = 0")
	columns   = `i.id, i.library_id, i.type, i.title, i.sort_title, i.year, i.season, i.number, i.released, i.overview, i.rating, i.duration_ms, i.playable, i.added_at,
		p.id, g.id, p.title, g.title, coalesce(pr.position, 0), coalesce(pr.length, 0), coalesce(pr.completed, 0), coalesce(pr.plays, 0), pr.updated_at, fav.item_id IS NOT NULL, ` +
		fmt.Sprintf(picture, "i.id", "poster") + `, ` + fmt.Sprintf(picture, "i.id", "backdrop") + `, ` + fmt.Sprintf(picture, "coalesce(g.id, p.id)", "backdrop") + `,
		(SELECT count(*) FROM items e WHERE e.parent_id = i.id AND +e.available = 1),
		CASE WHEN i.playable THEN 0 ELSE ` + fmt.Sprintf(below, "") + ` END, CASE WHEN i.playable THEN 0 ELSE ` + unwatched + ` END`
	watched = `(CASE WHEN i.playable THEN coalesce(pr.completed, 0) ELSE (` + unwatched + `) = 0 END)`
)

const from = ` FROM items i LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id
	LEFT JOIN progress pr ON pr.item_id = i.id AND pr.user_id = ?1 LEFT JOIN jellyfin_favorites fav ON fav.item_id = i.id AND fav.user_id = ?1 `

func (r *row) scan(scan func(...any) error) error {
	return scan(&r.id, &r.lib, &r.kind, &r.title, &r.sort, &r.year, &r.season, &r.number, &r.released, &r.overview, &r.rating, &r.duration, &r.playable, &r.added,
		&r.parent, &r.grand, &r.parentTitle, &r.grandTitle, &r.position, &r.length, &r.completed, &r.plays, &r.played, &r.favorite,
		&r.poster, &r.backdrop, &r.showBackdrop, &r.children, &r.episodes, &r.unwatched)
}

// kinds maps our item types to Jellyfin's. Other types are not shown to apps yet.
var kinds = map[string]string{"movie": "Movie", "show": "Series", "season": "Season", "episode": "Episode"}

func (s *service) userItem(r row) *UserData {
	d := &UserData{PlaybackPositionTicks: r.position * ticks, PlayCount: r.plays, IsFavorite: r.favorite, Played: r.completed, Key: s.id(idItem, r.id), ItemId: s.id(idItem, r.id)}
	if r.played.Valid {
		d.LastPlayedDate = stamp(r.played.Int64)
	}
	if !r.playable {
		d.UnplayedItemCount, d.Played = &r.unwatched, r.episodes > 0 && r.unwatched == 0
		if r.episodes > 0 {
			pct := 100 * float64(r.episodes-r.unwatched) / float64(r.episodes)
			d.PlayedPercentage = &pct
		}
	} else if r.position > 0 && r.length > 0 {
		pct := 100 * float64(r.position) / float64(r.length)
		d.PlayedPercentage = &pct
	}
	return d
}

func (s *service) dto(r row) Item {
	i := Item{Name: r.title, ServerId: s.serverID, Id: s.id(idItem, r.id), Etag: short(r.title, r.overview, r.poster, fmt.Sprint(r.duration)), DateCreated: stamp(r.added),
		CanDownload: r.playable, SortName: r.sort, OfficialRating: r.rating, Overview: r.overview, RunTimeTicks: r.duration * ticks, ProductionYear: r.year,
		IsFolder: !r.playable, Type: kinds[r.kind], UserData: s.userItem(r), ChildCount: r.children, RecursiveItemCount: r.episodes, LocationType: "FileSystem", MediaType: "Unknown",
		BackdropImageTags: []string{}, PrimaryImageAspectRatio: 2.0 / 3}
	// The core makes a picture from the video when there is no poster.
	i.ImageTags = map[string]string{"Primary": short(r.poster, fmt.Sprint(r.id, r.duration))}
	if r.backdrop != "" {
		i.BackdropImageTags = []string{short(r.backdrop)}
	}
	if len(r.released) == 10 {
		i.PremiereDate = r.released + "T00:00:00.0000000Z"
	}
	if r.playable {
		i.MediaType, i.VideoType = "Video", "VideoFile"
	}
	show, title := r.parent, r.parentTitle
	switch r.kind {
	case "season":
		i.IndexNumber = r.season
	case "episode":
		i.IndexNumber, i.ParentIndexNumber, i.PrimaryImageAspectRatio = r.number, r.season, 16.0/9
		if r.parent.Valid {
			i.SeasonId, i.SeasonName = s.id(idItem, r.parent.Int64), r.parentTitle.String
		}
		show, title = r.grand, r.grandTitle
	}
	if r.parent.Valid {
		i.ParentId = s.id(idItem, r.parent.Int64)
	} else {
		i.ParentId = s.id(idLibrary, r.lib)
	}
	if show.Valid {
		i.SeriesId, i.SeriesName = s.id(idItem, show.Int64), title.String
		i.SeriesPrimaryImageTag = short("show", fmt.Sprint(show.Int64))
		if r.showBackdrop != "" {
			i.ParentBackdropItemId, i.ParentBackdropImageTags = i.SeriesId, []string{short(r.showBackdrop)}
		}
	}
	return i
}

// want says which slower details to add.
type want struct{ tags, people, sources bool }

func (s *service) dtos(ctx context.Context, rows []row, w want) ([]Item, error) {
	out := make([]Item, len(rows))
	at := map[int64]int{}
	ids := make([]int64, len(rows))
	for n, r := range rows {
		out[n], at[r.id], ids[n] = s.dto(r), n, r.id
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	const these = `item_id IN (SELECT value FROM json_each(?))`
	if w.tags {
		if err := s.each(ctx, `SELECT item_id, kind, value FROM item_tags WHERE `+these+` ORDER BY value`, []any{string(raw)}, func(scan func(...any) error) error {
			var id int64
			var kind, value string
			if err := scan(&id, &kind, &value); err != nil {
				return err
			}
			i := &out[at[id]]
			switch kind {
			case "genre":
				i.Genres, i.GenreItems = append(i.Genres, value), append(i.GenreItems, Named{value, s.nameID(kind, value)})
			case "studio":
				i.Studios = append(i.Studios, Named{value, s.nameID(kind, value)})
			case "tag":
				i.Tags = append(i.Tags, value)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		names := map[string]string{"tmdb": "Tmdb", "tvdb": "Tvdb", "imdb": "Imdb"}
		if err := s.each(ctx, `SELECT item_id, source, value FROM item_external_ids WHERE `+these, []any{string(raw)}, func(scan func(...any) error) error {
			var id int64
			var source, value string
			if err := scan(&id, &source, &value); err != nil {
				return err
			}
			if names[source] == "" {
				return nil
			}
			i := &out[at[id]]
			if i.ProviderIds == nil {
				i.ProviderIds = map[string]string{}
			}
			i.ProviderIds[names[source]] = value
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if w.people {
		if err := s.each(ctx, `SELECT x.item_id, p.id, p.name, x.role, x.character FROM item_people x JOIN people p ON p.id = x.person_id WHERE x.`+these+` ORDER BY x.position`, []any{string(raw)}, func(scan func(...any) error) error {
			var id, person int64
			var name, role, character string
			if err := scan(&id, &person, &name, &role, &character); err != nil {
				return err
			}
			i := &out[at[id]]
			i.People = append(i.People, Person{name, s.id(idPerson, person), character, personKind(role)})
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if w.sources {
		if err := s.each(ctx, `SELECT x.item_id, f.id, f.rel, f.size, f.probe FROM item_files x JOIN files f ON f.id = x.file_id
			WHERE f.missing_at IS NULL AND x.`+these+` ORDER BY f.size DESC, f.id`, []any{string(raw)}, func(scan func(...any) error) error {
			var id int64
			var f library.MediaFile
			var rel, probe string
			if err := scan(&id, &f.ID, &rel, &f.Size, &probe); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(probe), &f.Probe); err != nil {
				return err
			}
			f.Name = path.Base(rel)
			i := &out[at[id]]
			src := s.source(i.Id, f, len(i.MediaSources) == 0)
			if len(i.MediaSources) == 0 {
				i.MediaStreams, i.Container = src.MediaStreams, src.Container
				if v := f.Probe.Video; v != nil {
					i.Width, i.Height = v.Width, v.Height
				}
				i.HasSubtitles = len(f.Probe.Subtitles) > 0
				for n, c := range f.Probe.Chapters {
					if c.Title == "" {
						c.Title = fmt.Sprintf("Chapter %d", n+1)
					}
					i.Chapters = append(i.Chapters, Chapter{c.StartMs * ticks, c.Title, stamp(0)})
				}
			}
			i.MediaSources = append(i.MediaSources, src)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func personKind(role string) string {
	switch role {
	case "actor", "director", "writer", "producer", "author", "artist", "composer":
		return strings.ToUpper(role[:1]) + role[1:]
	}
	return "Unknown"
}

// each runs a query and calls fn for every row.
func (s *service) each(ctx context.Context, query string, args []any, fn func(scan func(...any) error) error) error {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// source describes one version. The first has the item's own id, as in Jellyfin.
func (s *service) source(item string, f library.MediaFile, first bool) MediaSource {
	id := item
	if !first {
		id = s.id(idFile, f.ID)
	}
	p := f.Probe
	m := MediaSource{Protocol: "File", Id: id, Path: f.Name, Type: "Default", Container: p.Container, Size: f.Size, Name: strings.TrimSuffix(f.Name, path.Ext(f.Name)),
		ETag: short(id, fmt.Sprint(f.Size)), RunTimeTicks: p.DurationMs * ticks, SupportsTranscoding: true, SupportsDirectStream: true, SupportsDirectPlay: true, SupportsProbing: true,
		VideoType: "VideoFile", MediaAttachments: []any{}, Formats: []string{}, Bitrate: p.Bitrate, RequiredHttpHeaders: map[string]string{}, TranscodingSubProtocol: "http",
		MediaStreams: streamsOf(p), file: f}
	if m.Container == "" { // FFmpeg was missing during the scan
		m.Container = strings.TrimPrefix(strings.ToLower(path.Ext(f.Name)), ".")
	}
	if a := defaultAudio(p.Audio); a != nil {
		m.DefaultAudioStreamIndex = &a.Index
	}
	for i := range p.Subtitles {
		if t := &p.Subtitles[i]; t.Default || t.Forced {
			m.DefaultSubtitleStreamIndex = &t.Index
			break
		}
	}
	return m
}

func defaultAudio(tracks []media.Audio) *media.Audio {
	for i := range tracks {
		if tracks[i].Default {
			return &tracks[i]
		}
	}
	if len(tracks) > 0 {
		return &tracks[0]
	}
	return nil
}

func label(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " - ")
}

func streamsOf(p media.Probe) []MediaStream {
	out := []MediaStream{}
	add := func(m MediaStream) {
		m.AudioSpatialFormat = "None"
		if m.VideoRange == "" {
			m.VideoRange, m.VideoRangeType = "Unknown", "Unknown"
		}
		out = append(out, m)
	}
	if v := p.Video; v != nil {
		m := MediaStream{Type: "Video", Codec: v.Codec, Profile: v.Profile, Width: v.Width, Height: v.Height, BitDepth: v.BitDepth, AverageFrameRate: v.FPS, RealFrameRate: v.FPS,
			BitRate: p.Bitrate, Index: v.Index, IsDefault: true, VideoRange: "SDR", VideoRangeType: "SDR", DisplayTitle: fmt.Sprintf("%dp %s", v.Height, strings.ToUpper(v.Codec))}
		if v.HDR {
			m.VideoRange, m.VideoRangeType = "HDR", "HDR10"
			m.DisplayTitle += " HDR"
		}
		if v.Height > 0 {
			m.AspectRatio = "16:9"
			if float64(v.Width)/float64(v.Height) < 1.5 {
				m.AspectRatio = "4:3"
			}
		}
		add(m)
	}
	for _, a := range p.Audio {
		layout := map[int]string{1: "mono", 2: "stereo", 6: "5.1", 8: "7.1"}[a.Channels]
		add(MediaStream{Type: "Audio", Codec: a.Codec, Channels: a.Channels, ChannelLayout: layout, Language: a.Language, Title: a.Title, Index: a.Index, IsDefault: a.Default,
			DisplayTitle: label(a.Title, a.Language, strings.ToUpper(a.Codec), layout)})
	}
	for _, t := range p.Subtitles {
		add(MediaStream{Type: "Subtitle", Codec: t.Codec, Language: t.Language, Title: t.Title, Index: t.Index, IsDefault: t.Default, IsForced: t.Forced,
			IsTextSubtitleStream: t.Convertible(), SupportsExternalStream: t.Convertible(), DisplayTitle: label(t.Title, t.Language, strings.ToUpper(t.Codec))})
	}
	return out
}
