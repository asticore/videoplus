package convert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/nodes"
)

// ffmpeg runs a task that writes no file, and returns what it said. It keeps
// only the start and end, because a damaged file causes endless messages.
func (s *service) ffmpeg(ctx context.Context, args ...string) (string, error) {
	bin, err := s.Media.FFmpeg()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, append([]string{"-hide_banner", "-nostdin", "-nostats"}, args...)...)
	var out ends
	cmd.Stderr = &out
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return out.String(), err
}

type ends struct {
	head bytes.Buffer
	tail []byte
}

func (e *ends) Write(p []byte) (int, error) {
	n := len(p)
	if room := 8<<10 - e.head.Len(); room > 0 {
		k := min(room, len(p))
		e.head.Write(p[:k])
		p = p[k:]
	}
	e.tail = append(e.tail, p...)
	if len(e.tail) > 16<<10 {
		e.tail = append([]byte(nil), e.tail[len(e.tail)-8<<10:]...)
	}
	return n, nil
}

func (e *ends) String() string { return e.head.String() + string(e.tail) }

var ssimAll = regexp.MustCompile(`SSIM .*All:([0-9.]+|inf)`)

// samples compares short parts, spread over the film, with the original. Without
// an original it only decodes them.
func (s *service) samples(ctx context.Context, pl plan, made nodes.Location, original *nodes.Location) ([]float64, error) {
	fps := pl.probe.Video.FPS
	if fps <= 0 || fps > 240 {
		fps = 25
	}
	length := float64(pl.probe.DurationMs) / 1000
	const frames = 40
	pixels := "yuv420p"
	if pl.deep() {
		pixels = "yuv420p10le"
	}
	var out []float64
	for _, part := range []float64{0.08, 0.27, 0.48, 0.69, 0.9} {
		// Half way between two frames, so that rounding never skips one.
		start := (float64(int(length*part*fps)) + 0.5) / fps
		at := seconds(start)
		in, err := s.Nodes.Input(ctx, made)
		if err != nil {
			return nil, err
		}
		args := []string{"-loglevel", "info", "-ss", at, "-i", in}
		// Frames are matched by number, because file types round times differently.
		const number = "setpts=N/25/TB"
		if original == nil {
			args = append(args, "-map", "0:v:0", "-frames:v", strconv.Itoa(frames), "-f", "null", "-")
		} else {
			first, err := s.Nodes.Input(ctx, *original)
			if err != nil {
				return nil, err
			}
			from, trim := start, ""
			if c := pl.probe.Container; c != "mkv" && c != "mp4" && c != "webm" {
				// Recordings and other old types have no index, so a jump can land
				// too late. Jump well before the part and cut by time.
				from = max(0, start-12)
				trim = "trim=start=" + seconds(start-from) + ","
			}
			args = append(args, "-ss", seconds(from), "-i", first, "-filter_complex",
				fmt.Sprintf("[0:v:0]format=%s,settb=1/25,%s,setsar=1[a];[1:%d]%s%s,settb=1/25,%s,setsar=1[b];[a][b]ssim=shortest=1", pixels, number, pl.probe.Video.Index, trim, pl.filters(pixels), number),
				"-frames:v", strconv.Itoa(frames), "-an", "-sn", "-f", "null", "-")
		}
		said, err := s.ffmpeg(ctx, args...)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			return nil, err
		}
		if original == nil {
			if err != nil {
				return nil, errSample
			}
			continue
		}
		m := ssimAll.FindStringSubmatch(said)
		if err != nil || m == nil {
			// The connection to the computer with the files may be gone.
			if _, serr := s.stat(ctx, *original); serr != nil {
				return nil, serr
			}
			s.Log.Warn("could not compare a sample", "file", original.Rel, "output", said[max(0, len(said)-1000):])
			return nil, errSample
		}
		score := 1.0
		if m[1] != "inf" {
			if score, err = strconv.ParseFloat(m[1], 64); err != nil {
				return nil, err
			}
		}
		out = append(out, score)
	}
	return out, nil
}

func seconds(f float64) string { return strconv.FormatFloat(f, 'f', 4, 64) }

type checkRule struct {
	Thorough bool `json:"thorough"`
}

// queueChecks adds the videos of a library that were not checked since they
// last changed, or all of them.
func (s *service) queueChecks(ctx context.Context, lib int64, thorough, onlyNew bool, minAge int64) (int, error) {
	files, err := s.checkFiles(ctx, lib)
	if err != nil {
		return 0, err
	}
	done := map[int64]bool{}
	if onlyNew {
		rows, err := s.DB.QueryContext(ctx, `SELECT h.file_id FROM convert_health h JOIN files f ON f.id = h.file_id AND f.size = h.size AND f.modified_at = h.modified WHERE f.library_id = ? AND h.thorough >= ?`, lib, thorough)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return 0, err
			}
			done[id] = true
		}
		if err := rows.Close(); err != nil {
			return 0, err
		}
	}
	raw, err := json.Marshal(checkRule{thorough})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, f := range files {
		if done[f.id] || f.modified > db.Now()-minAge {
			continue
		}
		if err := s.add(ctx, "check", lib, f, string(raw), ""); err != nil {
			return n, err
		}
		n++
	}
	if n > 0 {
		s.changed()
		s.signal()
	}
	return n, nil
}

// check reads a whole file. Quick only follows the file's structure, which finds
// files that were cut off. Thorough also decodes every picture and sound.
func (s *service) check(ctx context.Context, t task) {
	var rule checkRule
	problem, err := "", json.Unmarshal(t.rule, &rule)
	var e nodes.Entry
	if err == nil {
		e, err = s.stat(ctx, t.at)
	}
	if err == nil {
		problem, err = s.damage(ctx, t.at, rule.Thorough)
	}
	if err != nil && s.interrupted(ctx, t, err) {
		return
	}
	save := context.WithoutCancel(ctx)
	if err != nil {
		s.Log.Warn("could not check a file", "file", t.at.Rel, "error", err)
	} else {
		_, err = s.DB.ExecContext(save, `INSERT INTO convert_health (file_id, size, modified, thorough, problem, checked_at) SELECT id, ?, ?, ?, ?, ? FROM files WHERE id = ?
			ON CONFLICT DO UPDATE SET size = excluded.size, modified = excluded.modified, thorough = excluded.thorough, problem = excluded.problem, checked_at = excluded.checked_at,
				requested_at = CASE WHEN size = excluded.size AND modified = excluded.modified THEN requested_at END`, e.Size, e.Modified, rule.Thorough, problem, db.Now(), t.file)
		s.log(ctx, "could not save a check", err)
	}
	_, err = s.DB.ExecContext(save, `DELETE FROM convert_tasks WHERE id = ?`, t.id)
	s.log(ctx, "could not finish a check", err)
}

// Complaints about timing or about writing say nothing about damage.
var harmless = regexp.MustCompile(`(?i)non.?monoton|invalid dts|invalid pts|timestamps are unset|last message repeated|not enough frames to estimate|\[null @`)

func (s *service) damage(ctx context.Context, l nodes.Location, thorough bool) (string, error) {
	node, err := s.Nodes.Get(l.Node)
	if err != nil {
		return "", err
	}
	if isPicture(l.Rel) {
		return s.pictureDamage(ctx, l)
	}
	p, err := node.Probe(ctx, l.Root, l.Rel)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, nodes.ErrOffline) || s.Media.Version(ctx) == "" {
			return "", err
		}
		return "The file cannot be opened. It is damaged or not a video.", nil
	}
	if p.Video == nil {
		return "There is no video in the file.", nil
	}
	in, err := s.Nodes.Input(ctx, l)
	if err != nil {
		return "", err
	}
	args := []string{"-loglevel", "error"}
	if thorough {
		// One file at a time and few threads, so the server stays quick.
		args = append(args, "-threads", "2")
	}
	args = append(args, "-i", in, "-map", "0:"+strconv.Itoa(p.Video.Index), "-map", "0:a?")
	if !thorough {
		args = append(args, "-c", "copy")
	}
	said, err := s.ffmpeg(ctx, append(args, "-f", "null", "-")...)
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "", err
	}
	var bad []string
	for line := range strings.Lines(said) {
		if line = strings.TrimSpace(line); line != "" && !harmless.MatchString(line) {
			bad = append(bad, line)
		}
	}
	if err == nil && len(bad) == 0 {
		return "", nil
	}
	if _, serr := s.stat(ctx, l); serr != nil {
		return "", serr // the computer went offline part way
	}
	if len(bad) == 0 {
		bad = []string{"It could not be read to the end."}
	}
	return "Parts of the file are damaged. " + strings.Join(bad[:min(2, len(bad))], " "), nil
}
