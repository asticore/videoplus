package photos

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/net/webdav"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Phones only let real apps work in the background. Until Video Plus has its
// own, any app that backs up to WebDAV can send photos here. It signs in with
// the account name and an API key as the password. Such an app may add files,
// but never replace or delete a photo.

const davPath = "/api/photos/dav/"

var davMethods = []string{"OPTIONS", "GET", "HEAD", "PUT", "DELETE", "PROPFIND", "PROPPATCH", "MKCOL", "MOVE", "COPY", "LOCK", "UNLOCK"}

var davLocks = sync.OnceValue(webdav.NewMemLS)

type authenticator interface {
	Authenticate(r *http.Request) (auth.User, bool, error)
}

func (s *service) handleDAV(w http.ResponseWriter, r *http.Request) error {
	_, key, _ := r.BasicAuth()
	signed := r.Clone(r.Context())
	signed.Header = http.Header{"X-Api-Key": {key}}
	u, ok, err := s.auth.Authenticate(signed)
	if err != nil {
		return err
	}
	if !ok || key == "" {
		w.Header().Set("WWW-Authenticate", `Basic realm="Video Plus photos", charset="UTF-8"`)
		return httpx.Unauthorized("Sign in with your name, and an API key as the password.")
	}
	if u.Blocked("photos") {
		return httpx.Forbidden("Your account cannot use photos.")
	}
	lib, root, err := s.personal(r.Context(), u)
	if err != nil {
		return err
	}
	if r.Method == http.MethodPut {
		return s.davPut(w, r, lib, root, u)
	}
	h := webdav.Handler{Prefix: strings.TrimSuffix(davPath, "/"), FileSystem: davFolder{webdav.Dir(root)}, LockSystem: davLocks()}
	h.ServeHTTP(w, r)
	if r.Method == "MOVE" || r.Method == "COPY" {
		s.touch(r.Context(), lib)
	}
	return nil
}

func (s *service) davPut(w http.ResponseWriter, r *http.Request, lib int64, root string, u auth.User) error {
	rel := strings.TrimPrefix(path.Clean("/"+r.PathValue("path")), "/")
	parts := strings.Split(rel, "/")
	for i := range parts {
		if parts[i] != tidyName(parts[i]) || parts[i] == "" {
			return httpx.BadRequest("That file name cannot be used here.")
		}
	}
	modified := int64(0)
	if v, err := strconv.ParseInt(r.Header.Get("X-OC-Mtime"), 10, 64); err == nil {
		modified = v * 1000
	}
	res, err := s.store(r.Context(), incoming{lib: lib, root: root, name: rel, rel: rel, modified: modified, body: r.Body, size: r.ContentLength, note: note{AddedBy: &u.ID}})
	if err != nil {
		return err
	}
	if modified > 0 {
		w.Header().Set("X-OC-Mtime", "accepted")
	}
	w.Header().Set("ETag", `"`+res.SHA256+`"`)
	w.WriteHeader(http.StatusCreated)
	return nil
}

// davFolder is a folder that can grow but not lose photos.
type davFolder struct{ webdav.Dir }

func isMedia(name string) bool { return slices.Contains(allExts, ext(name)) }

func (d davFolder) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_TRUNC) != 0 {
		if _, err := d.Stat(ctx, name); err == nil || !errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrPermission
		}
	}
	f, err := d.Dir.OpenFile(ctx, name, flag, 0o640)
	if err != nil {
		return nil, err
	}
	return davFile{f}, nil
}

// davFile leaves the bin and unfinished uploads out of folder lists.
type davFile struct{ webdav.File }

func (f davFile) Readdir(n int) ([]os.FileInfo, error) {
	list, err := f.File.Readdir(n)
	return slices.DeleteFunc(list, func(i os.FileInfo) bool { return strings.HasPrefix(i.Name(), ".") }), err
}

func (d davFolder) RemoveAll(ctx context.Context, name string) error {
	info, err := d.Stat(ctx, name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if isMedia(name) {
			return os.ErrPermission
		}
		return d.Dir.RemoveAll(ctx, name)
	}
	// os.Remove fails for a folder that still has something in it.
	return os.Remove(filepath.Join(string(d.Dir), filepath.FromSlash(path.Clean("/"+name))))
}

func (d davFolder) Rename(ctx context.Context, from, to string) error {
	// A photo renamed to something else could then be deleted.
	if isMedia(from) && (!strings.EqualFold(path.Ext(from), path.Ext(to)) || strings.HasPrefix(path.Base(to), ".")) {
		return os.ErrPermission
	}
	if _, err := d.Stat(ctx, to); err == nil {
		return os.ErrExist
	}
	return d.Dir.Rename(ctx, from, to)
}
