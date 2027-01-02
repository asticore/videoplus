package library

import (
	"context"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
)

// Titled returns movies and shows the user may see whose title contains word.
// Libraries left out of the general search stay out.
func (s *Service) Titled(ctx context.Context, u auth.User, word string) ([]Item, error) {
	where, args := s.visible(u)
	hide, kinds := s.without(func(k Kind) bool { return k.NoSearch })
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(word) + "%"
	args = append(append(args, kinds...), like)
	// Shortest first, so an exact title is never cut off by longer ones.
	return s.query(ctx, u, `WHERE `+where+` AND `+hide+` AND i.type IN ('movie','show') AND i.title LIKE ? ESCAPE '\' ORDER BY length(i.title), i.id LIMIT 200`, args...)
}
