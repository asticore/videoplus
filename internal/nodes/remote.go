package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/asticore/videoplus/internal/media"
)

// target is the body of requests about one file or folder.
type target struct {
	Root       string   `json:"root"`
	Rel        string   `json:"rel"`
	Extensions []string `json:"extensions,omitempty"`
}

// failure carries an error to the other computer.
type failure struct {
	Error string `json:"error"`
	Kind  string `json:"kind"`
}

// Errors the other end needs to recognise with errors.Is.
var kinds = map[string]error{"offline": ErrOffline, "ffmpeg": media.ErrNoFFmpeg, "missing": fs.ErrNotExist}

func fail(err error) failure {
	for k, e := range kinds {
		if errors.Is(err, e) {
			return failure{plain(err).Error(), k}
		}
	}
	return failure{plain(err).Error(), ""}
}

func (f failure) err() error {
	if e := kinds[f.Kind]; e != nil {
		return e
	}
	return errors.New(f.Error)
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		v = fail(err)
	}
	json.NewEncoder(w).Encode(v)
}

// send makes a request to the other end. A lost connection is ErrOffline.
func send(ctx context.Context, c *http.Client, method, path string, body io.Reader, length int64, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://videoplus"+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = length
	}
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrOffline
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		var f failure
		if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&f) != nil || f.Error == "" {
			return nil, fmt.Errorf("the other computer answered %s", res.Status)
		}
		return nil, f.err()
	}
	return res, nil
}

func call(ctx context.Context, c *http.Client, path string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	res, err := send(ctx, c, "POST", path, bytes.NewReader(raw), int64(len(raw)), nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrOffline
	}
	return nil
}

// remoteFile reads a file on another computer. It asks for data on the first
// read after a seek, so finding out the size costs nothing.
type remoteFile struct {
	ctx    context.Context
	client *http.Client
	path   string
	size   int64

	pos  int64
	body io.ReadCloser
}

func (f *remoteFile) Read(p []byte) (int, error) {
	if f.pos >= f.size {
		return 0, io.EOF
	}
	if f.body == nil {
		res, err := send(f.ctx, f.client, "GET", f.path, nil, 0, http.Header{"Range": {fmt.Sprintf("bytes=%d-", f.pos)}})
		if err != nil {
			return 0, err
		}
		if res.StatusCode != http.StatusPartialContent {
			res.Body.Close()
			return 0, errors.New("the other computer did not send the right part of the file")
		}
		f.body = res.Body
	}
	n, err := f.body.Read(p)
	f.pos += int64(n)
	if err != nil && f.pos < f.size {
		if f.ctx.Err() != nil {
			return n, f.ctx.Err()
		}
		return n, ErrOffline // the connection was lost part way
	}
	return n, err
}

func (f *remoteFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += f.pos
	case io.SeekEnd:
		offset += f.size
	}
	if offset < 0 {
		return 0, errors.New("seek before the start of the file")
	}
	if offset != f.pos {
		f.Close()
		f.pos = offset
	}
	return offset, nil
}

func (f *remoteFile) Close() error {
	if f.body == nil {
		return nil
	}
	err := f.body.Close()
	f.body = nil
	return err
}

// Remote is a joined computer, seen from the main host.
type Remote struct {
	id      int64
	client  *http.Client
	host    *Host
	changes bool
}

func (r *Remote) Walk(ctx context.Context, root string, extensions []string) (out WalkResult, err error) {
	err = call(ctx, r.client, "/walk", target{Root: root, Extensions: extensions}, &out)
	return out, err
}

func (r *Remote) ReadDir(ctx context.Context, root, rel string) (out []string, err error) {
	err = call(ctx, r.client, "/readdir", target{Root: root, Rel: rel}, &out)
	return out, err
}

func (r *Remote) Probe(ctx context.Context, root, rel string) (out media.Probe, err error) {
	err = call(ctx, r.client, "/probe", target{Root: root, Rel: rel}, &out)
	return out, err
}

func (r *Remote) Browse(ctx context.Context, path string) (out Listing, err error) {
	err = call(ctx, r.client, "/browse", target{Root: path}, &out)
	return out, err
}

func fileURL(root, rel string) string {
	return "/file?" + url.Values{"root": {root}, "rel": {rel}}.Encode()
}

func (r *Remote) Open(ctx context.Context, root, rel string) (io.ReadSeekCloser, Entry, error) {
	var e Entry
	if err := call(ctx, r.client, "/stat", target{Root: root, Rel: rel}, &e); err != nil {
		return nil, e, err
	}
	return &remoteFile{ctx: ctx, client: r.client, path: fileURL(root, rel), size: e.Size}, e, nil
}

// Input returns a loopback address, because ffmpeg cannot use the connection.
func (r *Remote) Input(_ context.Context, root, rel string) (string, error) {
	return r.host.bridge.url(Location{r.id, root, rel})
}

// create saves a new file, and fails if there is one already.
func (r *Remote) create(ctx context.Context, root, rel string, body io.Reader, size int64) error {
	if !r.changes {
		return errNoChanges
	}
	res, err := send(ctx, r.client, "PUT", fileURL(root, rel), io.NopCloser(body), size, nil)
	if err == nil {
		res.Body.Close()
	}
	return err
}

// Add saves a small file beside the media, and fails if there is one already.
func (r *Remote) Add(ctx context.Context, root, rel string, data []byte) error {
	return r.create(ctx, root, rel, bytes.NewReader(data), int64(len(data)))
}

var errNoChanges = errors.New("the owner of that computer has not allowed changes in its folders")

// convertRequest is a Task as the worker sees it. Input and Output are only set
// for files in the worker's own shared folders. Otherwise it fetches the input
// from the main host, and sends the output back.
type convertRequest struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"` // the output's file name
	From   string   `json:"from"` // the input's file name
	Args   []string `json:"args"`
	Input  *target  `json:"input"`
	Output *target  `json:"output"`
}

// convertUpdate is one line of the answer. The last one has Done or Failed.
type convertUpdate struct {
	Micros int64    `json:"us,omitempty"`
	Done   bool     `json:"done,omitempty"`
	Failed *failure `json:"failed,omitempty"`
}

// Convert runs a task on this computer. The files can be on any computer.
// ErrOffline means the connection was lost, so another worker can take over.
func (r *Remote) Convert(ctx context.Context, t Task, report func(time.Duration)) error {
	if err := r.host.checkOutput(ctx, t.Output); err != nil {
		return err
	}
	id, end := r.host.begin(r.id, t)
	defer end()
	req := convertRequest{ID: id, Name: base(t.Output.Rel), From: base(t.Input.Rel), Args: t.Args}
	if t.Input.Node == r.id {
		req.Input = &target{Root: t.Input.Root, Rel: t.Input.Rel}
	}
	if t.Output.Node == r.id {
		req.Output = &target{Root: t.Output.Root, Rel: t.Output.Rel}
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	res, err := send(ctx, r.client, "POST", "/convert", bytes.NewReader(raw), int64(len(raw)), nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	for d := json.NewDecoder(res.Body); ; {
		var u convertUpdate
		if err := d.Decode(&u); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrOffline
		}
		switch {
		case u.Failed != nil:
			return u.Failed.err()
		case u.Done:
			return nil
		case u.Micros > 0:
			report(time.Duration(u.Micros) * time.Microsecond)
		}
	}
}

// serveFile answers a request for a file, or a part of it.
func serveFile(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, e Entry) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Modified", strconv.FormatInt(e.Modified, 10))
	http.ServeContent(w, r, "", time.UnixMilli(e.Modified), f)
}
