package watching

import (
	"crypto/rand"
	"maps"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// A television that is cast to fetches the video itself and has no sign-in, so
// it gets an address that works for one file for a few hours.
type casts struct {
	mu   sync.Mutex
	list map[string]ticket
}

type ticket struct {
	user  auth.User
	file  int64
	until time.Time
}

func newCasts() *casts { return &casts{list: map[string]ticket{}} }

const castLife = 6 * time.Hour

type CastInput struct {
	FileID int64 `json:"fileId"`
}

type Cast struct {
	Path string `json:"path"`
	Type string `json:"type"` // the content type
}

func (s *service) castRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/watching/cast", Access: httpx.User, Summary: "An address for a television to play one file without signing in", Req: CastInput{}, Resp: Cast{}, Handle: s.handleNewCast},
		{Method: "GET", Path: "/api/watching/cast/{token}", Summary: "The file of a cast address", Handle: s.handleCast},
	}
}

func (s *service) handleNewCast(w http.ResponseWriter, r *http.Request) error {
	var in CastInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u := auth.From(r.Context())
	f, err := s.Library.File(r.Context(), u, in.FileID)
	if err != nil {
		return err
	}
	mime := videoTypes[strings.ToLower(path.Ext(f.Name))]
	if mime == "" {
		return httpx.BadRequest("A television cannot play this kind of file as it is.")
	}
	token := rand.Text()
	s.casts.mu.Lock()
	defer s.casts.mu.Unlock()
	maps.DeleteFunc(s.casts.list, func(_ string, t ticket) bool { return time.Now().After(t.until) })
	// Full: drop the one that ends first, so one person cannot cut everyone off.
	if len(s.casts.list) >= 1000 {
		oldest := ""
		for k, t := range s.casts.list {
			if oldest == "" || t.until.Before(s.casts.list[oldest].until) {
				oldest = k
			}
		}
		delete(s.casts.list, oldest)
	}
	s.casts.list[token] = ticket{u, f.ID, time.Now().Add(castLife)}
	return httpx.JSON(w, Cast{Path: "/api/watching/cast/" + token, Type: mime})
}

func (s *service) handleCast(w http.ResponseWriter, r *http.Request) error {
	s.casts.mu.Lock()
	t, ok := s.casts.list[r.PathValue("token")]
	s.casts.mu.Unlock()
	if !ok || time.Now().After(t.until) {
		return httpx.NotFound("This address has expired. Cast again.")
	}
	// Checked every time, so removing someone's access stops their television too.
	f, err := s.Library.File(r.Context(), t.user, t.file)
	if err != nil {
		return err
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	return s.send(w, r, *f.Location, videoTypes[strings.ToLower(path.Ext(f.Name))])
}
