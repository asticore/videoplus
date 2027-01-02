package metadata

import (
	"bytes"
	"os"
)

// ourPicture reports whether the file at p is a copy of the one downloaded for
// this item, which makes it safe to replace.
func ourPicture(p, cache string) bool {
	a, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	b, err := os.ReadFile(cache)
	return err == nil && bytes.Equal(a, b)
}
