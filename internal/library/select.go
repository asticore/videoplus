package library

import (
	"context"

	"github.com/asticore/videoplus/internal/auth"
)

// Select returns those of the items that the user may see, in the order asked.
func (s *Service) Select(ctx context.Context, u auth.User, ids []int64) ([]Item, error) {
	return s.pick(ctx, u, ids, func(Kind) bool { return false })
}

// Mixed is Select for lists that mix libraries, such as Home and history. It
// leaves out kinds with their own page and those kept out of search.
func (s *Service) Mixed(ctx context.Context, u auth.User, ids []int64) ([]Item, error) {
	return s.pick(ctx, u, ids, func(k Kind) bool { return k.Page != "" || k.NoSearch })
}

func (s *Service) pick(ctx context.Context, u auth.User, ids []int64, hide func(Kind) bool) ([]Item, error) {
	out := []Item{}
	if len(ids) == 0 {
		return out, nil
	}
	where, args := s.visible(u)
	not, kinds := s.without(hide)
	args = append(args, kinds...)
	marks := ""
	for _, id := range ids {
		marks += ",?"
		args = append(args, id)
	}
	found, err := s.query(ctx, u, "WHERE "+where+" AND "+not+" AND i.id IN ("+marks[1:]+")", args...)
	if err != nil {
		return nil, err
	}
	byID := map[int64]Item{}
	for _, i := range found {
		byID[i.ID] = i
	}
	for _, id := range ids {
		if i, ok := byID[id]; ok {
			out = append(out, i)
		}
	}
	return out, nil
}
