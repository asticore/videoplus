package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
)

// ErrJoined ends Run after this computer was added to another server. It no
// longer is a main server, so the caller starts nodes.Agent instead.
var ErrJoined = errors.New("this computer joined another server")

type JoinInput struct {
	Link string `json:"link"`
	// SetupCode is only needed from outside the local network.
	SetupCode string `json:"setupCode"`
}

// Joined has the key that opens the joined computer's page from another device.
type Joined struct {
	Key string `json:"key"`
}

// NeedsSetup reports whether no account exists yet.
func (s *Server) NeedsSetup(ctx context.Context) (bool, error) { return s.auth.NeedsSetup(ctx) }

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) error {
	var in JoinInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	return s.auth.FirstRun(r, in.SetupCode, func() error {
		select {
		case <-s.joined:
			return httpx.Conflict("This computer is joining a server already.")
		default:
		}
		a, err := nodes.NewAgent(s.cfg.DataDir, Version, s.media, s.log)
		if err != nil {
			return err
		}
		key, err := a.Join(in.Link)
		if err != nil {
			return httpx.BadRequest("Could not join: %v.", err)
		}
		close(s.joined) // Run still finishes this answer
		return httpx.JSON(w, Joined{key})
	})
}
