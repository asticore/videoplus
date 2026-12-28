package arr

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dlclark/regexp2/v2"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/httpx"
)

// Format is a custom format: a name for releases that meet some conditions. A
// profile gives it a score. It works like the ones in Sonarr and Radarr.
type Format struct {
	ID         int64       `json:"id"`
	Name       string      `json:"name"`
	Conditions []Condition `json:"conditions"`
	InNames    bool        `json:"inNames"` // include in {Custom Formats} when renaming
	// Guide is the TRaSH Guides id when the format is kept in sync.
	Guide string `json:"guide"`
}

// Condition is one test. A format matches when, for every type of condition it
// has, all required ones hold and at least one holds.
type Condition struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // see conditionTypes
	Value    string `json:"value"`
	Negate   bool   `json:"negate"`
	Required bool   `json:"required"`
}

var conditionTypes = map[string]bool{
	"title":      true, // pattern for the release name
	"edition":    true, // pattern
	"group":      true, // pattern for the release group
	"source":     true, // a release.Source
	"resolution": true, // 1080
	"modifier":   true, // a release.Modifier
	"language":   true, // ISO 639-1 code, original, or any
	"size":       true, // gigabytes: 5-20
	"flag":       true, // freeleech or repack
	"pack":       true, // season, multi or single
	"year":       true, // 1990-1999
}

var formats = document[Format]{kind: "format", id: func(f *Format) *int64 { return &f.ID }}

func init() { formats.check = checkFormat }

func checkFormat(ctx context.Context, s *Service, f *Format) error {
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" {
		return httpx.BadRequest("Give the format a name.")
	}
	if len(f.Conditions) == 0 {
		return httpx.BadRequest("Add at least one condition.")
	}
	all, err := formats.list(ctx, s.db)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(all, func(o Format) bool { return o.ID != f.ID && strings.EqualFold(o.Name, f.Name) }) {
		return httpx.Conflict("There is already a format with that name.")
	}
	for i := range f.Conditions {
		c := &f.Conditions[i]
		if !conditionTypes[c.Type] {
			return httpx.BadRequest("%q is not a type of condition.", c.Type)
		}
		switch c.Type {
		case "title", "edition", "group":
			if _, err := pattern(c.Value); err != nil {
				return httpx.BadRequest("The pattern of %q is not valid: %v.", c.Name, err)
			}
		case "size", "year":
			if _, _, err := span(c.Value); err != nil {
				return httpx.BadRequest("Write %q as a range, such as 5-20.", c.Name)
			}
		}
	}
	return nil
}

var patterns sync.Map // text to *regexp2.Regexp

// pattern compiles a .NET style pattern, which is what the guides use. The time
// limit stops a bad one from hanging a search.
func pattern(text string) (*regexp2.Regexp, error) {
	if p, ok := patterns.Load(text); ok {
		return p.(*regexp2.Regexp), nil
	}
	p, err := regexp2.Compile(text, regexp2.IgnoreCase)
	if err != nil {
		return nil, err
	}
	p.MatchTimeout = 200 * time.Millisecond
	patterns.Store(text, p)
	return p, nil
}

func matches(text, in string) bool {
	p, err := pattern(text)
	if err != nil {
		return false
	}
	ok, err := p.MatchString(in)
	return ok && err == nil
}

// span reads 5-20, 5- or -20.
func span(s string) (lo, hi float64, err error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, fmt.Errorf("%q is not a range", s)
	}
	hi = math.Inf(1)
	if a = strings.TrimSpace(a); a != "" {
		if lo, err = strconv.ParseFloat(a, 64); err != nil {
			return
		}
	}
	if b = strings.TrimSpace(b); b != "" {
		hi, err = strconv.ParseFloat(b, 64)
	}
	return
}

// subject is what formats are tested against.
type subject struct {
	release.Release
	Size      int64
	Original  string // the title's own language
	Freeleech bool
	Units     int
	Year      int
}

func (c Condition) holds(x subject) bool {
	ok := false
	switch c.Type {
	case "title":
		ok = matches(c.Value, x.Raw)
	case "edition":
		ok = x.Edition != "" && matches(c.Value, x.Edition)
	case "group":
		ok = x.Group != "" && matches(c.Value, x.Group)
	case "source":
		ok = string(x.Quality.Source) == c.Value
	case "resolution":
		ok = strconv.Itoa(x.Quality.Resolution) == strings.TrimSuffix(c.Value, "p")
	case "modifier":
		ok = string(x.Quality.Modifier) == c.Value
	case "language":
		want := c.Value
		if want == "original" {
			want = x.Original
		}
		switch {
		case c.Value == "any":
			ok = true
		case len(x.Languages) == 0: // a name that does not say is taken to be in the original language
			ok = want != "" && want == x.Original
		default:
			ok = slices.Contains(x.Languages, want)
		}
	case "size":
		lo, hi, err := span(c.Value)
		gb := float64(x.Size) / (1 << 30)
		ok = err == nil && gb > lo && gb <= hi
	case "year":
		lo, hi, err := span(c.Value)
		ok = err == nil && float64(x.Year) >= lo && float64(x.Year) <= hi
	case "flag":
		ok = c.Value == "freeleech" && x.Freeleech || c.Value == "repack" && x.Repack
	case "pack":
		kind := "single"
		if x.Pack {
			kind = "season"
		} else if x.Units > 1 {
			kind = "multi"
		}
		ok = kind == c.Value
	}
	return ok != c.Negate
}

func (f Format) match(x subject) bool {
	any := map[string]bool{}
	for _, c := range f.Conditions {
		ok := c.holds(x)
		if c.Required && !ok {
			return false
		}
		any[c.Type] = any[c.Type] || ok
	}
	for _, ok := range any {
		if !ok {
			return false
		}
	}
	return len(any) > 0
}
