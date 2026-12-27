package convert

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/nodes"
)

// mover is a computer that lets us put a new file in the place of an old one.
type mover interface {
	Rename(ctx context.Context, root, from, to string) error // fails when to exists
	Remove(ctx context.Context, root, rel string) error
}

var errNoMove = errors.New("files on that computer cannot be replaced yet")

func (s *service) mover(node int64) (mover, error) {
	n, err := s.Nodes.Get(node)
	if err != nil {
		return nil, err
	}
	if m, ok := n.(mover); ok {
		return m, nil
	}
	return nil, errNoMove
}

// names lists the files next to rel.
func (s *service) names(ctx context.Context, l nodes.Location) ([]string, error) {
	n, err := s.Nodes.Get(l.Node)
	if err != nil {
		return nil, err
	}
	dir := path.Dir(l.Rel)
	if dir == "." {
		dir = ""
	}
	return n.ReadDir(ctx, l.Root, dir)
}

func has(names []string, rel string) bool { return slices.Contains(names, path.Base(rel)) }

// taken is has for systems that ignore case, and skips the original itself.
func taken(names []string, rel, original string) bool {
	return slices.ContainsFunc(names, func(n string) bool {
		return strings.EqualFold(n, path.Base(rel)) && n != path.Base(original)
	})
}

func (s *service) stat(ctx context.Context, l nodes.Location) (nodes.Entry, error) {
	f, e, err := s.Nodes.Open(ctx, l)
	if err != nil {
		return e, err
	}
	return e, f.Close()
}

// removeIfThere deletes one of our own hidden files.
func (s *service) removeIfThere(ctx context.Context, l nodes.Location) error {
	if !strings.HasPrefix(path.Base(l.Rel), ".videoplus-") {
		return fmt.Errorf("refusing to delete %s", l.Rel)
	}
	names, err := s.names(ctx, l)
	if err != nil || !has(names, l.Rel) {
		return err
	}
	m, err := s.mover(l.Node)
	if err != nil {
		return err
	}
	return m.Remove(ctx, l.Root, l.Rel)
}
