package dubbing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
)

// longest is what ElevenLabs takes in one dub.
const longest = 180 * time.Minute

// dub sends the video's sound to ElevenLabs, waits for the dubbed sound and
// returns the file it was saved to. The picture is never sent.
func (s *service) dub(ctx context.Context, f library.MediaFile, video, lang, dir string, report jobs.Report) (string, error) {
	k, err := s.elevenKey(ctx)
	if err != nil || k == "" {
		return "", errors.Join(err, errors.New("no ElevenLabs key is saved"))
	}
	var id string
	err = s.db.QueryRowContext(ctx, `SELECT dubbing_id FROM dubbing_jobs WHERE file_id = ? AND language = ?`, f.ID, lang).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		if time.Duration(f.Probe.DurationMs)*time.Millisecond > longest {
			return "", errors.New("this video is over 3 hours, which is more than ElevenLabs takes")
		}
		report(0.05, "Reading the sound")
		sound := filepath.Join(dir, "sound.m4a")
		if err := s.media.RunLong(ctx, "-i", video, "-map", "0:a:0", "-vn", "-ac", "2", "-c:a", "aac", "-b:a", "192k", "file:"+sound); err != nil {
			return "", err
		}
		report(0.15, "Sending to ElevenLabs")
		if id, err = s.start(ctx, k, sound, f.Name, lang); err != nil {
			return "", err
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO dubbing_jobs (file_id, language, dubbing_id) VALUES (?, ?, ?)`, f.ID, lang, id)
	}
	if err != nil {
		return "", err
	}
	report(0.3, "ElevenLabs is dubbing")
	ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
	defer cancel()
	forget := func() error {
		_, err := s.db.ExecContext(context.WithoutCancel(ctx), `DELETE FROM dubbing_jobs WHERE file_id = ? AND language = ?`, f.ID, lang)
		return err
	}
	for {
		var state struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		res, err := s.call(ctx, k, "GET", "/v1/dubbing/"+url.PathEscape(id), "", nil)
		if err != nil {
			return "", err
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&state)
		res.Body.Close()
		if err != nil {
			return "", err
		}
		if state.Status == "dubbed" {
			break
		}
		if state.Status != "dubbing" {
			return "", errors.Join(fmt.Errorf("ElevenLabs could not dub this: %s %s", state.Status, state.Error), forget())
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(s.poll):
		}
	}
	res, err := s.call(ctx, k, "GET", "/v1/dubbing/"+url.PathEscape(id)+"/audio/"+url.PathEscape(lang), "", nil)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	name := filepath.Join(dir, "dubbed")
	return name, save(name, res.Body)
}

// start uploads the sound as it is read, so a long film is never held in memory.
func (s *service) start(ctx context.Context, k, sound, name, lang string) (string, error) {
	f, err := os.Open(sound)
	if err != nil {
		return "", err
	}
	defer f.Close()
	body, w := io.Pipe()
	defer body.Close()
	form := multipart.NewWriter(w)
	go func() {
		err := form.WriteField("target_lang", lang)
		if err == nil {
			err = form.WriteField("name", name)
		}
		var part io.Writer
		if err == nil {
			part, err = form.CreateFormFile("file", "sound.m4a")
		}
		if err == nil {
			_, err = io.Copy(part, f)
		}
		if err == nil {
			err = form.Close()
		}
		w.CloseWithError(err)
	}()
	res, err := s.call(ctx, k, "POST", "/v1/dubbing", form.FormDataContentType(), body)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		ID string `json:"dubbing_id"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil || out.ID == "" {
		return "", errors.Join(err, errors.New("ElevenLabs did not start a dub"))
	}
	return out.ID, nil
}

func (s *service) call(ctx context.Context, k, method, path, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.api+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("xi-api-key", k)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ElevenLabs can't be reached: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		res.Body.Close()
		return nil, fmt.Errorf("ElevenLabs answered %s: %s", res.Status, strings.TrimSpace(string(text)))
	}
	return res, nil
}
