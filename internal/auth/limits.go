package auth

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Limits is what an account may not do. The zero value limits nothing. Admins
// have no limits.
type Limits struct {
	// MaxAge hides video rated for people older than this. 0 is no limit.
	MaxAge int `json:"maxAge"`
	// HideUnrated also hides video without a known age rating, while MaxAge is set.
	HideUnrated bool `json:"hideUnrated"`
	// BlockedGenres hides anything with one of these genres or tags.
	BlockedGenres []string `json:"blockedGenres"`
	// BlockedModules switches feature areas off for this account.
	BlockedModules []string `json:"blockedModules"`
	// NoDownloads stops offline copies and downloads.
	NoDownloads bool `json:"noDownloads"`
	// DownloadGB is how much the account can download in 7 days. 0 is no limit.
	DownloadGB int `json:"downloadGb"`
	// MaxHeight is the tallest video the account is sent, to save bandwidth.
	MaxHeight int `json:"maxHeight"`
}

// Blocked reports whether a feature area is off for this user.
func (u User) Blocked(module string) bool {
	return module != "" && slices.Contains(u.Limits.BlockedModules, module)
}

// Restricted reports whether some content in a visible library is hidden.
func (u User) Restricted() bool {
	return u.Limits.MaxAge > 0 || len(u.Limits.BlockedGenres) > 0
}

// ItemFilter returns SQL that hides what the user's age limit and blocked genres
// rule out. alias names the items table in the query. LibraryFilter already adds
// it for the column "i.library_id".
func (u User) ItemFilter(alias string) (string, []any) {
	where, args := []string{"1"}, []any{}
	if a := u.Limits.MaxAge; a > 0 {
		unrated := "1"
		if u.Limits.HideUnrated {
			unrated = "0"
		}
		// Episodes and seasons go by the rating of their show.
		rating := `coalesce(nullif(` + alias + `.rating, ''), (SELECT coalesce(nullif(up.rating, ''), top.rating) FROM items up
			LEFT JOIN items top ON top.id = up.parent_id WHERE up.id = ` + alias + `.parent_id), '')`
		where = append(where, `CASE WHEN `+alias+`.type NOT IN ('movie', 'show', 'season', 'episode') THEN 1
			WHEN age_of(`+rating+`) < 0 THEN `+unrated+` ELSE age_of(`+rating+`) <= `+strconv.Itoa(a)+` END`)
	}
	if n := len(u.Limits.BlockedGenres); n > 0 {
		where = append(where, `NOT EXISTS (SELECT 1 FROM item_tags bt WHERE bt.item_id IN (`+alias+`.id, `+alias+`.parent_id,
			(SELECT parent_id FROM items WHERE id = `+alias+`.parent_id))
			AND bt.kind IN ('genre', 'tag') AND bt.value COLLATE NOCASE IN (`+strings.TrimSuffix(strings.Repeat("?,", n), ",")+`))`)
		for _, g := range u.Limits.BlockedGenres {
			args = append(args, g)
		}
	}
	return "(" + strings.Join(where, " AND ") + ")", args
}

func checkLimits(l *Limits) error {
	if l.MaxAge < 0 || l.MaxAge > 21 || l.MaxHeight < 0 {
		return httpx.BadRequest("That age or quality limit is not valid.")
	}
	if l.DownloadGB < 0 || l.DownloadGB > 1_000_000 {
		return httpx.BadRequest("That download limit is not valid.")
	}
	clean := []string{}
	for _, g := range l.BlockedGenres {
		if g = strings.TrimSpace(g); g != "" {
			clean = append(clean, g)
		}
	}
	if len(clean) > 100 {
		return httpx.BadRequest("Block at most 100 genres.")
	}
	l.BlockedGenres = clean
	return nil
}

// Load reads an account with everything that decides what it may see. Use it for
// work done on someone's behalf.
func Load(ctx context.Context, q db.Querier, id int64) (User, error) {
	u := User{ID: id, Libraries: []int64{}}
	var limits string
	err := q.QueryRowContext(ctx, `SELECT name, role, all_libraries, limits, coalesce(email, ''), email_verified FROM users WHERE id = ?`, id).Scan(&u.Name, &u.Role, &u.AllLibraries, &limits, &u.Email, &u.EmailVerified)
	if err != nil {
		return u, err
	}
	if u.Admin() {
		u.AllLibraries = true
	} else if err := json.Unmarshal([]byte(limits), &u.Limits); err != nil {
		return u, err
	}
	rows, err := q.QueryContext(ctx, `SELECT library_id FROM user_libraries WHERE user_id = ? ORDER BY library_id`, id)
	if err != nil {
		return u, err
	}
	defer rows.Close()
	for rows.Next() {
		var lib int64
		if err := rows.Scan(&lib); err != nil {
			return u, err
		}
		u.Libraries = append(u.Libraries, lib)
	}
	return u, rows.Err()
}
