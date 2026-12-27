package nodes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
)

// Converting replaces a file in steps that can be undone: the original gets a
// hidden name, the new file takes its place, and the original is removed later.
// Rename and Remove allow those steps and no others.

const hiddenPrefix = ".videoplus-"

type renameRequest struct {
	Root string `json:"root"`
	From string `json:"from"`
	To   string `json:"to"`
}

// checkRename only allows giving a file a hidden name or taking it away again.
// The extension stays, so a media file cannot become another kind of file.
func checkRename(from, to string) error {
	if path.Dir(from) != path.Dir(to) || !strings.EqualFold(path.Ext(from), path.Ext(to)) ||
		strings.HasPrefix(path.Base(from), hiddenPrefix) == strings.HasPrefix(path.Base(to), hiddenPrefix) {
		return fmt.Errorf("%s cannot be renamed to %s", from, to)
	}
	return nil
}

func isFile(p string) error {
	st, err := os.Lstat(p)
	if err == nil && !st.Mode().IsRegular() {
		err = errors.New("that is not a file")
	}
	return err
}

// Rename gives a file a hidden name in its own folder, or its normal name back.
// It fails when there is already a file called to.
func (l *Local) Rename(_ context.Context, root, from, to string) error {
	if err := checkRename(from, to); err != nil {
		return err
	}
	a, err := resolve(root, from)
	if err != nil {
		return err
	}
	b, err := resolve(root, to)
	if err != nil {
		return err
	}
	if err := isFile(a); err != nil {
		return err
	}
	if _, err := os.Lstat(b); err == nil {
		return fmt.Errorf("%s already exists", to)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(a, b)
}

// Remove deletes one file with a hidden name, for good.
func (l *Local) Remove(_ context.Context, root, rel string) error {
	if !strings.HasPrefix(path.Base(rel), hiddenPrefix) {
		return fmt.Errorf("%s cannot be removed, because Video Plus did not set it aside", rel)
	}
	p, err := resolve(root, rel)
	if err != nil {
		return err
	}
	if err := isFile(p); err != nil {
		return err
	}
	return os.Remove(p)
}

// Rename is Local.Rename on the joined computer, if its owner allows changes.
func (r *Remote) Rename(ctx context.Context, root, from, to string) error {
	if !r.changes {
		return errNoChanges
	}
	var ok bool
	return call(ctx, r.client, "/rename", renameRequest{root, from, to}, &ok)
}

// Remove is Local.Remove on the joined computer, if its owner allows changes.
func (r *Remote) Remove(ctx context.Context, root, rel string) error {
	if !r.changes {
		return errNoChanges
	}
	var ok bool
	return call(ctx, r.client, "/remove", target{Root: root, Rel: rel}, &ok)
}
