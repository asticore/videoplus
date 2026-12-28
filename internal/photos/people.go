package photos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Face is where someone is in a photo, as parts of its width and height.
type Face struct {
	ID       int64   `json:"id"`
	PersonID *int64  `json:"personId"`
	Name     string  `json:"name"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	W        float64 `json:"w"`
	H        float64 `json:"h"`
}

// faces lists who is in a photo. Someone who only sees a photo through a shared
// album does not see names from the owner's space.
func (s *service) faces(ctx context.Context, p photo, allowed bool) ([]Face, error) {
	out := []Face{}
	if !allowed {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, f.person_id, coalesce(p.name, ''), f.x, f.y, f.w, f.h FROM photos_faces f LEFT JOIN photos_people p ON p.id = f.person_id WHERE f.item_id = ? ORDER BY f.x`, p.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f Face
		if err := rows.Scan(&f.ID, &f.PersonID, &f.Name, &f.X, &f.Y, &f.W, &f.H); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Person is someone who is in several photos.
type Person struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Hidden    bool   `json:"hidden"`
	Count     int    `json:"count"` // photos you can see
	Face      int64  `json:"face"`  // changes with the picture; add it to its address
	CanChange bool   `json:"canChange"`
}

type PersonInput struct {
	Name   *string `json:"name"`
	Hidden *bool   `json:"hidden"`
	Face   *int64  `json:"face"`  // the face to show
	Merge  []int64 `json:"merge"` // people who are this same person
}

type FaceInput struct {
	Person int64  `json:"person"` // 0 for nobody
	Name   string `json:"name"`   // a new person, instead of person
}

func mayName(u auth.User, owner int64) bool { return owner == u.ID || owner == 0 && u.Admin() }

func (s *service) handlePeople(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	where, args, err := s.where(r.Context(), u, Filter{})
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT pe.id, pe.name, pe.hidden, pe.owner_id, coalesce(pe.face_id, min(fa.id)), count(DISTINCT p.item_id)`+from+`
		JOIN photos_faces fa ON fa.item_id = p.item_id JOIN photos_people pe ON pe.id = fa.person_id WHERE `+where+` GROUP BY pe.id ORDER BY pe.name = '', count(DISTINCT p.item_id) DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Person{}
	for rows.Next() {
		var p Person
		var owner int64
		if err := rows.Scan(&p.ID, &p.Name, &p.Hidden, &owner, &p.Face, &p.Count); err != nil {
			return err
		}
		p.CanChange = mayName(u, owner)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) person(ctx context.Context, u auth.User, id int64) (owner int64, err error) {
	if err := s.db.QueryRowContext(ctx, `SELECT owner_id FROM photos_people WHERE id = ?`, id).Scan(&owner); err != nil {
		return 0, err
	}
	if !mayName(u, owner) {
		return 0, httpx.Forbidden("Only the owner of these photos can change who is in them.")
	}
	return owner, nil
}

func (s *service) handleEditPerson(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in PersonInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	owner, err := s.person(ctx, u, id)
	if err != nil {
		return err
	}
	for _, other := range in.Merge {
		o, err := s.person(ctx, u, other)
		if err != nil {
			return err
		}
		if o != owner || other == id {
			return httpx.BadRequest("These people are in different spaces, so they cannot become one.")
		}
	}
	if in.Name != nil {
		*in.Name = strings.TrimSpace(*in.Name)
		if len(*in.Name) > 100 {
			return httpx.BadRequest("That name is too long.")
		}
	}
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		run := func(q string, args ...any) error { _, err := tx.ExecContext(ctx, q, args...); return err }
		if in.Name != nil {
			if err := run(`UPDATE photos_people SET name = ? WHERE id = ?`, *in.Name, id); err != nil {
				return err
			}
		}
		if in.Hidden != nil {
			if err := run(`UPDATE photos_people SET hidden = ? WHERE id = ?`, *in.Hidden, id); err != nil {
				return err
			}
		}
		if in.Face != nil {
			if err := run(`UPDATE photos_people SET face_id = ?1 WHERE id = ?2 AND EXISTS (SELECT 1 FROM photos_faces WHERE id = ?1 AND person_id = ?2)`, *in.Face, id); err != nil {
				return err
			}
		}
		for _, other := range in.Merge {
			if err := run(`UPDATE photos_people SET name = (SELECT name FROM photos_people WHERE id = ?2) WHERE id = ?1 AND name = ''`, id, other); err != nil {
				return err
			}
			if err := run(`UPDATE photos_faces SET person_id = ?, fixed = 1 WHERE person_id = ?`, id, other); err != nil {
				return err
			}
			if err := run(`DELETE FROM photos_people WHERE id = ?`, other); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.changed()
	return httpx.NoContent(w)
}

func (s *service) handleFace(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in FaceInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	var owner int64
	var old *int64
	if err := s.db.QueryRowContext(ctx, `SELECT owner_id, person_id FROM photos_faces WHERE id = ?`, id).Scan(&owner, &old); err != nil {
		return err
	}
	if !mayName(u, owner) {
		return httpx.Forbidden("Only the owner of this photo can change who is in it.")
	}
	in.Name = strings.TrimSpace(in.Name)
	if len(in.Name) > 100 {
		return httpx.BadRequest("That name is too long.")
	}
	if in.Person != 0 {
		o, err := s.person(ctx, u, in.Person)
		if err != nil {
			return err
		}
		if o != owner {
			return httpx.BadRequest("That person is in another space.")
		}
	}
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var person *int64
		if in.Person != 0 {
			person = &in.Person
		} else if in.Name != "" {
			var n int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM photos_people WHERE owner_id = ? AND name = ? COLLATE NOCASE`, owner, in.Name).Scan(&n)
			if errors.Is(err, sql.ErrNoRows) {
				err = tx.QueryRowContext(ctx, `INSERT INTO photos_people (owner_id, name) VALUES (?, ?) RETURNING id`, owner, in.Name).Scan(&n)
			}
			if err != nil {
				return err
			}
			person = &n
		}
		if _, err := tx.ExecContext(ctx, `UPDATE photos_faces SET person_id = ?, fixed = 1 WHERE id = ?`, person, id); err != nil {
			return err
		}
		if old == nil {
			return nil
		}
		return tidyPerson(ctx, tx, *old)
	}); err != nil {
		return err
	}
	s.changed()
	return httpx.NoContent(w)
}

// tidyPerson removes someone who is not in any photo any more.
func tidyPerson(ctx context.Context, tx *sql.Tx, id int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE photos_people SET face_id = NULL WHERE id = ?1 AND face_id NOT IN (SELECT id FROM photos_faces WHERE person_id = ?1)`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM photos_people WHERE id = ?1 AND NOT EXISTS (SELECT 1 FROM photos_faces WHERE person_id = ?1)`, id)
	return err
}

// handlePersonPicture sends a square picture of someone's face.
func (s *service) handlePersonPicture(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	var face, item int64
	var f Face
	where, args, err := s.where(ctx, u, Filter{})
	if err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT fa.id, fa.item_id, fa.x, fa.y, fa.w, fa.h`+from+`JOIN photos_faces fa ON fa.item_id = p.item_id JOIN photos_people pe ON pe.id = fa.person_id
		WHERE pe.id = ? AND `+where+` ORDER BY fa.id = pe.face_id DESC, fa.id LIMIT 1`, append([]any{id}, args...)...).Scan(&face, &item, &f.X, &f.Y, &f.W, &f.H); err != nil {
		return err
	}
	final := filepath.Join(s.cache, "large", "faces", fmt.Sprintf("%d.jpg", face))
	if _, err := os.Stat(final); err != nil {
		p, err := s.photo(ctx, u, item)
		if err != nil {
			return err
		}
		large, err := s.thumb(ctx, p, "large")
		if err != nil {
			return problem(err)
		}
		in, err := os.Open(large)
		if err != nil {
			return err
		}
		img, err := jpeg.Decode(in)
		in.Close()
		if err != nil {
			return problem(err)
		}
		if err := saveJPEG(final, shrink(crop(img, f), 1, image.Pt(240, 240)), 85); err != nil {
			return err
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, final)
	return nil
}

// crop cuts out a square around a face, with some room around it.
func crop(img image.Image, f Face) image.Image {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	side := min(max(f.W*w, f.H*h)*1.6, w, h)
	x, y := (f.X+f.W/2)*w-side/2, (f.Y+f.H/2)*h-side/2
	x, y = max(0, min(x, w-side)), max(0, min(y, h-side))
	out := image.NewRGBA(image.Rect(0, 0, int(side), int(side)))
	draw.Draw(out, out.Rect, img, b.Min.Add(image.Pt(int(x), int(y))), draw.Src)
	return out
}

// alike compares two vectors: 1 for the same, around 0 for unrelated.
func alike(a, b []byte) float64 {
	if len(a) != len(b) {
		return 0
	}
	var ab, aa, bb int
	for i := range a {
		x, y := int(int8(a[i])), int(int8(b[i]))
		ab, aa, bb = ab+x*y, aa+x*x, bb+y*y
	}
	if aa == 0 || bb == 0 {
		return 0
	}
	return float64(ab) / math.Sqrt(float64(aa)*float64(bb))
}

type known struct {
	id, person int64
	vec        []byte
	old        bool // was compared with the others before
}

// How alike two faces must be. The model's makers call two faces the same from
// 0.363. Grouping compares each face with thousands, so it asks for more.
const (
	sameFace  = 0.5
	likelyOne = 0.42
)

// group decides who new faces are, by the people that they look most like. A
// new person starts once three faces that nobody claimed look alike.
func (s *service) group(ctx context.Context, owner int64) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, coalesce(person_id, 0), vec, grouped, fixed FROM photos_faces WHERE owner_id = ? ORDER BY id`, owner)
	if err != nil {
		return err
	}
	defer rows.Close()
	var all, open []known
	for rows.Next() {
		var k known
		var fixed bool
		if err := rows.Scan(&k.id, &k.person, &k.vec, &k.old, &fixed); err != nil {
			return err
		}
		if k.person != 0 {
			all = append(all, k)
		} else if !fixed {
			open = append(open, k)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if !slices.ContainsFunc(open, func(k known) bool { return !k.old }) {
		return nil
	}
	found := map[int64][]int64{} // person to faces
	left := open[:0]
	for _, k := range open {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if k.old {
			left = append(left, k)
		} else if p := whose(k.vec, all); p != 0 {
			k.person = p
			all = append(all, k)
			found[p] = append(found[p], k.id)
		} else {
			left = append(left, k)
		}
	}
	const enough = 3
	for i := range left {
		if left[i].person != 0 || left[i].old {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		group := []int{i}
		for j := range left {
			if j != i && left[j].person == 0 && alike(left[i].vec, left[j].vec) >= sameFace {
				group = append(group, j)
			}
		}
		if len(group) < enough {
			continue
		}
		var id int64
		if err := s.db.QueryRowContext(ctx, `INSERT INTO photos_people (owner_id, face_id) VALUES (?, ?) RETURNING id`, owner, left[i].id).Scan(&id); err != nil {
			return err
		}
		var members []known
		for _, j := range group {
			left[j].person = id
			members = append(members, left[j])
			found[id] = append(found[id], left[j].id)
		}
		for j := range left { // others who look like someone in the new group
			if left[j].person == 0 && whose(left[j].vec, members) != 0 {
				left[j].person = id
				found[id] = append(found[id], left[j].id)
			}
		}
	}
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE photos_faces SET grouped = 1 WHERE owner_id = ?`, owner); err != nil {
			return err
		}
		for person, faces := range found {
			for _, f := range faces {
				if _, err := tx.ExecContext(ctx, `UPDATE photos_faces SET person_id = ? WHERE id = ? AND fixed = 0 AND EXISTS (SELECT 1 FROM photos_people WHERE id = ?)`, person, f, person); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// whose returns the person with the most and closest matches, or 0.
func whose(vec []byte, all []known) int64 {
	type score struct {
		sum, best float64
		n         int
	}
	votes := map[int64]*score{}
	for _, k := range all {
		if a := alike(vec, k.vec); a >= likelyOne {
			v := votes[k.person]
			if v == nil {
				v = &score{}
				votes[k.person] = v
			}
			v.sum, v.best, v.n = v.sum+a, max(v.best, a), v.n+1
		}
	}
	var who int64
	top := 0.0
	ids := []int64{}
	for id := range votes {
		ids = append(ids, id)
	}
	slices.Sort(ids) // the same answer every time
	for _, id := range ids {
		if v := votes[id]; (v.best >= sameFace || v.n >= 3) && v.best+0.01*float64(min(v.n, 10)) > top {
			who, top = id, v.best+0.01*float64(min(v.n, 10))
		}
	}
	return who
}
