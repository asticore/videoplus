package livetv

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no time zone list of its own

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// maxPlanned stops a loose rule from planning thousands of recordings.
const maxPlanned = 50

// Rule records what the TV guide lists, again and again.
type Rule struct {
	ID      int64  `json:"id"`
	Channel string `json:"channel"`
	RuleInput

	user int64
}

// RuleInput says what to record. It needs a title, words or a category.
type RuleInput struct {
	Title string `json:"title"`
	// Match is "exact" (the default) or "contains", for the title.
	Match string `json:"match"`
	// Words are looked for in the title, subtitle and description, separated by
	// commas. One of them is enough.
	Words     string `json:"words"`
	Category  string `json:"category"`
	ChannelID int64  `json:"channelId"` // 0 is any channel
	GroupID   int64  `json:"groupId"`   // 0 is any group
	Country   string `json:"country"`
	NewOnly   bool   `json:"newOnly"` // skips programmes the guide calls repeats
	// Days are the days it may start on, bit 0 being Sunday. 0 is any day.
	Days int `json:"days"`
	// From and To are minutes after midnight in Zone between which it may
	// start. The same value twice is any time.
	From int    `json:"from"`
	To   int    `json:"to"`
	Zone string `json:"zone"`
	// PadBefore and PadAfter are extra minutes, instead of the usual ones.
	PadBefore *int `json:"padBefore"`
	PadAfter  *int `json:"padAfter"`
}

// Preview is what a rule would record from the guide as it is now.
type Preview struct {
	Total    int       `json:"total"`
	Listings []Listing `json:"listings"`
}

// clean puts a rule in order and says what is wrong with it.
func (in *RuleInput) clean() error {
	in.Title, in.Words, in.Category = strings.TrimSpace(in.Title), strings.Join(terms(in.Words), ", "), strings.TrimSpace(in.Category)
	in.Country = strings.ToUpper(strings.TrimSpace(in.Country))
	if in.Match != "contains" {
		in.Match = "exact"
	}
	if in.Title == "" && in.Words == "" && in.Category == "" {
		return httpx.BadRequest("Give a title, words to look for or a category.")
	}
	if in.Days &= 127; in.Days == 127 {
		in.Days = 0
	}
	if in.From < 0 || in.From >= 24*60 || in.To < 0 || in.To >= 24*60 {
		return httpx.BadRequest("Choose times of day.")
	}
	if in.From == in.To {
		in.From, in.To = 0, 0
	}
	if in.Days == 0 && in.From == in.To {
		in.Zone = ""
	} else if _, err := time.LoadLocation(in.Zone); err != nil {
		return httpx.BadRequest("That time zone is not known.")
	}
	for _, p := range []*int{in.PadBefore, in.PadAfter} {
		if p != nil && (*p < 0 || *p > 180) {
			return httpx.BadRequest("Extra minutes must be between 0 and 180.")
		}
	}
	return nil
}

func terms(words string) []string {
	var out []string
	for w := range strings.SplitSeq(words, ",") {
		if w = strings.TrimSpace(w); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// when tells whether a programme starts on a wanted day and time.
func (in RuleInput) when(start int64, zone *time.Location) bool {
	t := time.UnixMilli(start).In(zone)
	if in.Days != 0 && in.Days&(1<<t.Weekday()) == 0 {
		return false
	}
	m := t.Hour()*60 + t.Minute()
	switch {
	case in.From == in.To:
		return true
	case in.From < in.To:
		return m >= in.From && m < in.To
	}
	return m >= in.From || m < in.To // past midnight
}

// matches lists what a rule would record, soonest first.
func (s *service) matches(ctx context.Context, in RuleInput, visibility string) ([]airing, error) {
	where, args := `p.start > ? AND c.hidden = 0 AND g.hidden = 0 AND `+visibility, []any{db.Now() - 60_000}
	add := func(cond string, v ...any) { where, args = where+" AND "+cond, append(args, v...) }
	if in.Title != "" && in.Match == "contains" {
		add(`p.title LIKE ? ESCAPE '\'`, like(in.Title))
	} else if in.Title != "" {
		add(`p.title = ? COLLATE NOCASE`, in.Title)
	}
	if words := terms(in.Words); len(words) > 0 {
		var any_ []string
		var v []any
		for _, w := range words {
			any_ = append(any_, `p.title || ' ' || p.subtitle || ' ' || p.description LIKE ? ESCAPE '\'`)
			v = append(v, like(w))
		}
		add("("+strings.Join(any_, " OR ")+")", v...)
	}
	if in.Category != "" {
		add(`p.category LIKE ? ESCAPE '\'`, like(in.Category))
	}
	if in.ChannelID != 0 {
		add(`c.id = ?`, in.ChannelID)
	}
	if in.GroupID != 0 {
		add(`c.group_id = ?`, in.GroupID)
	}
	if in.Country != "" {
		add(`c.country = ?`, in.Country)
	}
	if in.NewOnly {
		add(`p.repeat = 0`)
	}
	zone, err := time.LoadLocation(in.Zone)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.name, `+programmeColumns+` FROM livetv_programmes p JOIN livetv_channels c ON c.guide_id = p.guide_id JOIN livetv_groups g ON g.id = c.group_id
		WHERE `+where+` ORDER BY p.start, g.position, c.position`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []airing
	seen := map[string]bool{}
	for len(out) < 500 && rows.Next() {
		var a airing
		if err := rows.Scan(append([]any{&a.channel, &a.name}, a.fields()...)...); err != nil {
			return nil, err
		}
		if k := same(a.Title, a.Subtitle, a.Season, a.Episode, a.Start); !seen[k] && in.when(a.Start, zone) {
			seen[k] = true
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

const ruleColumns = `x.id, x.user_id, x.title, x.match, x.words, x.category, coalesce(x.channel_id, 0), x.group_id, x.country, x.new_only, x.days, x.from_min, x.to_min, x.zone, x.pad_before, x.pad_after,
	coalesce((SELECT c.name FROM livetv_channels c WHERE c.id = x.channel_id), '')`

func (s *service) rules(ctx context.Context, where string, args ...any) ([]Rule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+ruleColumns+` FROM livetv_rules x WHERE `+where+` ORDER BY x.title, x.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var x Rule
		var before, after int
		if err := rows.Scan(&x.ID, &x.user, &x.Title, &x.Match, &x.Words, &x.Category, &x.ChannelID, &x.GroupID, &x.Country, &x.NewOnly, &x.Days, &x.From, &x.To, &x.Zone, &before, &after, &x.Channel); err != nil {
			return nil, err
		}
		if before >= 0 {
			x.PadBefore = &before
		}
		if after >= 0 {
			x.PadAfter = &after
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// covers tells whether a rule already records all another one asks for.
func (in RuleInput) covers(other RuleInput) bool {
	if in.ChannelID == 0 {
		other.ChannelID = 0
	}
	in.Title, other.Title = strings.ToLower(in.Title), strings.ToLower(other.Title)
	in.PadBefore, in.PadAfter, other.PadBefore, other.PadAfter = nil, nil, nil, nil
	return in == other
}

func (s *service) handleAddRule(w http.ResponseWriter, r *http.Request) error {
	var in RuleInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if _, err := s.mayRecord(ctx, u); err != nil {
		return err
	}
	if err := in.clean(); err != nil {
		return err
	}
	out := Rule{RuleInput: in}
	if in.ChannelID != 0 {
		c, err := s.channel(ctx, u, in.ChannelID)
		if err != nil {
			return err
		}
		out.Channel = c.Name
	}
	have, err := s.rules(ctx, "1")
	if err != nil {
		return err
	}
	if slices.ContainsFunc(have, func(x Rule) bool { return x.covers(in) }) {
		return httpx.Conflict("That is already being recorded.")
	}
	pad := func(p *int) int {
		if p == nil {
			return -1
		}
		return *p
	}
	if err := s.db.QueryRowContext(ctx, `INSERT INTO livetv_rules (user_id, title, match, words, category, channel_id, group_id, country, new_only, days, from_min, to_min, zone, pad_before, pad_after, created_at)
		VALUES (?, ?, ?, ?, ?, nullif(?, 0), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, u.ID, in.Title, in.Match, in.Words, in.Category, in.ChannelID, in.GroupID, in.Country, in.NewOnly, in.Days, in.From, in.To, in.Zone, pad(in.PadBefore), pad(in.PadAfter), db.Now()).Scan(&out.ID); err != nil {
		return err
	}
	if err := s.applyRules(ctx); err != nil {
		return err
	}
	s.changed("recordings")
	return httpx.Created(w, out)
}

func (s *service) handlePreviewRule(w http.ResponseWriter, r *http.Request) error {
	var in RuleInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if err := in.clean(); err != nil {
		return err
	}
	list, err := s.matches(r.Context(), in, visible(auth.From(r.Context())))
	if err != nil {
		return err
	}
	out := Preview{Total: len(list), Listings: []Listing{}}
	for _, a := range list[:min(len(list), 30)] {
		out.Listings = append(out.Listings, Listing{ChannelID: a.channel, Channel: a.name, Programme: a.Programme})
	}
	return httpx.JSON(w, out)
}

// applyRule plans what one rule matches in the guide, and drops what left it.
func (s *service) applyRule(ctx context.Context, r Rule, set Settings) (changed bool, err error) {
	list, err := s.matches(ctx, r.RuleInput, "1")
	if err != nil {
		return false, err
	}
	before, after := set.PadBefore, set.PadAfter
	if r.PadBefore != nil {
		before = *r.PadBefore
	}
	if r.PadAfter != nil {
		after = *r.PadAfter
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, coalesce(rule_id, 0), coalesce(channel_id, 0), title, subtitle, season, episode, start, status FROM livetv_recordings WHERE status <> 'failed'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		have := map[string]bool{}
		type slot struct{ channel, start int64 }
		planned := map[slot]int64{}
		for rows.Next() {
			var id, rule int64
			var at slot
			var title, subtitle, status string
			var season, episode int
			if err := rows.Scan(&id, &rule, &at.channel, &title, &subtitle, &season, &episode, &at.start, &status); err != nil {
				return err
			}
			if rule == r.ID && status == "scheduled" {
				planned[at] = id
			} else {
				have[same(title, subtitle, season, episode, at.start)] = true
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		count := 0
		for _, a := range list {
			k := same(a.Title, a.Subtitle, a.Season, a.Episode, a.Start)
			if have[k] || count == maxPlanned {
				continue
			}
			have[k] = true
			count++
			at := slot{a.channel, a.Start}
			if planned[at] != 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE livetv_recordings SET stop = ? WHERE id = ?`, a.Stop, planned[at]); err != nil {
					return err
				}
				delete(planned, at)
				continue
			}
			changed = true
			if _, err := tx.ExecContext(ctx, `INSERT INTO livetv_recordings (user_id, rule_id, channel_id, channel_name, title, subtitle, description, season, episode, start, stop, pad_before, pad_after, status, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'scheduled', ?)`, r.user, r.ID, a.channel, a.name, a.Title, a.Subtitle, a.Description, a.Season, a.Episode, a.Start, a.Stop, before, after, db.Now()); err != nil {
				return err
			}
		}
		for at, id := range planned { // no longer in the guide
			if at.start < db.Now()+int64(before)*60_000 {
				continue // about to start, or late to be marked as recording
			}
			changed = true
			if _, err := tx.ExecContext(ctx, `DELETE FROM livetv_recordings WHERE id = ? AND status = 'scheduled'`, id); err != nil {
				return err
			}
		}
		return nil
	})
	return changed, err
}
