package adult

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/asticore/videoplus/internal/httpx"
)

// The queries follow the schema of stash-box, which StashDB runs.

type stashImage struct {
	URL string `json:"url"`
}

type stashStudio struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Images []stashImage `json:"images"`
}

type stashScene struct {
	ID       string       `json:"id"`
	Title    string       `json:"title"`
	Date     string       `json:"release_date"`
	Details  string       `json:"details"`
	Duration int          `json:"duration"` // seconds
	Images   []stashImage `json:"images"`
	Studio   *stashStudio `json:"studio"`
	Cast     []struct {
		Performer struct {
			Name string `json:"name"`
		} `json:"performer"`
	} `json:"performers"`
}

func (s stashScene) performers() []string {
	out := []string{}
	for _, c := range s.Cast {
		out = append(out, c.Performer.Name)
	}
	return out
}

func image(l []stashImage) string {
	if len(l) == 0 {
		return ""
	}
	return l[0].URL
}

const sceneFields = `id title release_date details duration images { url } studio { id name } performers { performer { name } }`

// ask sends one GraphQL query to the details service.
func (s *service) ask(ctx context.Context, query string, vars map[string]any, out any) error {
	c, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if c.APIKey == "" {
		return httpx.BadRequest("Add your StashDB API key under Settings, Private.")
	}
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("ApiKey", c.APIKey)
	res, err := s.http.Do(req)
	if err != nil {
		return errors.New("the details service could not be reached")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the details service answered %d", res.StatusCode)
	}
	var in struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&in); err != nil {
		return fmt.Errorf("the details service sent an answer that could not be read: %w", err)
	}
	if len(in.Errors) > 0 {
		return fmt.Errorf("the details service said: %s", in.Errors[0].Message)
	}
	return json.Unmarshal(in.Data, out)
}

func (s *service) studios(ctx context.Context, term string) ([]stashStudio, error) {
	var out struct {
		Q struct {
			Studios []stashStudio `json:"studios"`
		} `json:"queryStudios"`
	}
	err := s.ask(ctx, `query($input: StudioQueryInput!) { queryStudios(input: $input) { studios { id name images { url } } } }`,
		map[string]any{"input": map[string]any{"names": term, "per_page": 20}}, &out)
	return out.Q.Studios, err
}

// studio finds one studio by id or by exact name. It returns nil when there is
// none.
func (s *service) studio(ctx context.Context, by, value string) (*stashStudio, error) {
	var out struct {
		Studio *stashStudio `json:"findStudio"`
	}
	kind := "ID"
	if by == "name" {
		kind = "String"
	}
	err := s.ask(ctx, fmt.Sprintf(`query($v: %s) { findStudio(%s: $v) { id name images { url } } }`, kind, by), map[string]any{"v": value}, &out)
	return out.Studio, err
}

type stashPerformer struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Hint   string       `json:"disambiguation"` // tells two people with a name apart
	Images []stashImage `json:"images"`
}

func (s *service) performers(ctx context.Context, term string) ([]stashPerformer, error) {
	var out struct {
		Q struct {
			Performers []stashPerformer `json:"performers"`
		} `json:"queryPerformers"`
	}
	err := s.ask(ctx, `query($input: PerformerQueryInput!) { queryPerformers(input: $input) { performers { id name disambiguation images { url } } } }`,
		map[string]any{"input": map[string]any{"names": term, "per_page": 20}}, &out)
	return out.Q.Performers, err
}

// performer returns nil when there is no one with that id.
func (s *service) performer(ctx context.Context, id string) (*stashPerformer, error) {
	var out struct {
		Performer *stashPerformer `json:"findPerformer"`
	}
	err := s.ask(ctx, `query($v: ID!) { findPerformer(id: $v) { id name disambiguation images { url } } }`, map[string]any{"v": id}, &out)
	return out.Performer, err
}

// scenes returns one page of the scenes of a studio, or when by is performers
// of a performer, newest first, on one date when date is given.
func (s *service) scenes(ctx context.Context, by, id, date string, page int) ([]stashScene, error) {
	input := map[string]any{by: map[string]any{"value": []string{id}, "modifier": "INCLUDES"}, "page": page, "per_page": 100, "sort": "DATE", "direction": "DESC"}
	if date != "" {
		input["date"] = map[string]any{"value": date, "modifier": "EQUALS"}
	}
	var out struct {
		Q struct {
			Scenes []stashScene `json:"scenes"`
		} `json:"queryScenes"`
	}
	err := s.ask(ctx, `query($input: SceneQueryInput!) { queryScenes(input: $input) { scenes { `+sceneFields+` } } }`, map[string]any{"input": input}, &out)
	return out.Q.Scenes, err
}
