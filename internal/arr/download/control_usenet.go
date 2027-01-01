package download

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
)

// SABnzbd

func (s *sabnzbd) Can() []string { return []string{CanPause, CanOrder, CanSpeed} }

func (s *sabnzbd) Pause(ctx context.Context, id string, hold bool) error {
	name := "resume"
	if hold {
		name = "pause"
	}
	var a map[string]any
	return s.call(ctx, url.Values{"mode": {"queue"}, "name": {name}, "value": {id}}, nil, "", &a)
}

func (s *sabnzbd) Order(ctx context.Context, id, where string) error {
	var q struct {
		Queue struct {
			Slots []struct {
				ID string `json:"nzo_id"`
			} `json:"slots"`
		} `json:"queue"`
	}
	if err := s.call(ctx, url.Values{"mode": {"queue"}, "limit": {"500"}}, nil, "", &q); err != nil {
		return err
	}
	ids := make([]string, len(q.Queue.Slots))
	for i, x := range q.Queue.Slots {
		ids[i] = x.ID
	}
	at := slices.Index(ids, id)
	if at < 0 {
		return errGone
	}
	to, err := place(at, len(ids), where)
	if err != nil || to == at {
		return err
	}
	var a map[string]any
	return s.call(ctx, url.Values{"mode": {"switch"}, "value": {id}, "value2": {strconv.Itoa(to)}}, nil, "", &a)
}

// place is where something at a position in a list of n ends up.
func place(at, n int, where string) (int, error) {
	switch where {
	case "top":
		return 0, nil
	case "up":
		return max(0, at-1), nil
	case "down":
		return min(n-1, at+1), nil
	case "bottom":
		return n - 1, nil
	}
	return 0, errOrder
}

func (s *sabnzbd) Status(ctx context.Context) (Status, error) {
	var q struct {
		Queue struct {
			Speed string `json:"kbpersec"`
			Limit string `json:"speedlimit_abs"` // bytes per second
			Free  string `json:"diskspace2"`     // GB where finished ones go
		} `json:"queue"`
	}
	if err := s.call(ctx, url.Values{"mode": {"queue"}, "limit": {"1"}}, nil, "", &q); err != nil {
		return Status{}, err
	}
	num := func(v string) float64 { f, _ := strconv.ParseFloat(v, 64); return f }
	return Status{Down: int64(num(q.Queue.Speed) * 1024), Limit: Speed{Down: int64(num(q.Queue.Limit))}, Free: int64(num(q.Queue.Free) * (1 << 30))}, nil
}

func (s *sabnzbd) SetSpeed(ctx context.Context, v Speed) error {
	limit := "0"
	if v.Down > 0 {
		limit = strconv.FormatInt(max(1, v.Down/1024), 10) + "K"
	}
	var a map[string]any
	return s.call(ctx, url.Values{"mode": {"config"}, "name": {"speedlimit"}, "value": {limit}}, nil, "", &a)
}

// NZBGet

func (n *nzbget) Can() []string { return []string{CanPause, CanOrder, CanSpeed} }

func (n *nzbget) edit(ctx context.Context, id, command, param string) error {
	num, err := strconv.Atoi(id)
	if err != nil {
		return errGone
	}
	var ok bool
	if err := n.call(ctx, &ok, "editqueue", command, param, []int{num}); err != nil {
		return err
	}
	if !ok {
		return errors.New("NZBGet did not do it. The download may have finished")
	}
	return nil
}

func (n *nzbget) Pause(ctx context.Context, id string, hold bool) error {
	if hold {
		return n.edit(ctx, id, "GroupPause", "")
	}
	return n.edit(ctx, id, "GroupResume", "")
}

func (n *nzbget) Order(ctx context.Context, id, where string) error {
	switch where {
	case "top":
		return n.edit(ctx, id, "GroupMoveTop", "")
	case "up":
		return n.edit(ctx, id, "GroupMoveOffset", "-1")
	case "down":
		return n.edit(ctx, id, "GroupMoveOffset", "1")
	case "bottom":
		return n.edit(ctx, id, "GroupMoveBottom", "")
	}
	return errOrder
}

func (n *nzbget) Status(ctx context.Context) (Status, error) {
	var s struct {
		Rate  int64 `json:"DownloadRate"`
		Limit int64 `json:"DownloadLimit"`
		Free  int64 `json:"FreeDiskSpaceMB"`
	}
	err := n.call(ctx, &s, "status")
	return Status{Down: s.Rate, Limit: Speed{Down: s.Limit}, Free: s.Free << 20}, err
}

func (n *nzbget) SetSpeed(ctx context.Context, v Speed) error {
	kb := v.Down / 1024
	if v.Down > 0 {
		kb = max(1, kb)
	}
	var ok bool
	return n.call(ctx, &ok, "rate", kb)
}
