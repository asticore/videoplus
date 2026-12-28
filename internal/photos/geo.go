package photos

import (
	"bytes"
	"cmp"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// Every place with at least 5,000 people, from GeoNames (geonames.org), which
// allows this under CC BY 4.0. Looking places up here means that no other
// service learns where photos were taken.
//
//go:embed data/cities.bin.gz
var cityData []byte

type city struct {
	lat, lon float64
	country  uint8
	people   int // in hundreds
	name     string
}

type atlas struct {
	countries [][2]string // code and name
	cities    []city      // from south to north
}

// openAtlas takes about 5 MB, so keep it only for as long as it is needed.
func openAtlas() (*atlas, error) {
	z, err := gzip.NewReader(bytes.NewReader(cityData))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(z)
	if err != nil {
		return nil, err
	}
	num := func() int {
		v, n := binary.Uvarint(raw)
		raw = raw[n:]
		return int(v)
	}
	a := &atlas{}
	for n := num(); n > 0; n-- {
		code := string(raw[:2])
		raw = raw[2:]
		size := num()
		a.countries = append(a.countries, [2]string{code, string(raw[:size])})
		raw = raw[size:]
	}
	a.cities = make([]city, num())
	lat := 0
	for i := range a.cities {
		lat += num()
		a.cities[i].lat = float64(lat)/1000 - 90
	}
	for i := range a.cities {
		a.cities[i].lon = float64(int(raw[0])|int(raw[1])<<8|int(raw[2])<<16)/1000 - 180
		raw = raw[3:]
	}
	for i := range a.cities {
		a.cities[i].country = raw[i]
	}
	raw = raw[len(a.cities):]
	for i := range a.cities {
		a.cities[i].people = num()
	}
	names := strings.Split(string(raw), "\n")
	for i := range a.cities {
		a.cities[i].name = names[i]
	}
	return a, nil
}

// near names the place a photo was taken. Large cities reach further out than
// small ones. city is empty in the wild, and both are empty far out at sea.
func (a *atlas) near(lat, lon float64) (country, name string) {
	const far = 200.0 // kilometres
	first, _ := slices.BinarySearchFunc(a.cities, lat-far/111, func(c city, v float64) int { return cmp.Compare(c.lat, v) })
	best, at, gap := math.Inf(1), -1, 0.0
	for i := first; i < len(a.cities) && a.cities[i].lat < lat+far/111; i++ {
		c := &a.cities[i]
		if d := math.Abs(c.lon - lon); math.Min(d, 360-d)*111*math.Cos(lat*math.Pi/180) > far+50 {
			continue
		}
		d := distance(lat, lon, c.lat, c.lon)
		if score := d - 0.01*math.Pow(float64(c.people)*100, 0.45); d < far && score < best {
			best, at, gap = score, i, d
		}
	}
	if at < 0 {
		return "", ""
	}
	c := a.cities[at]
	if gap < 50 {
		name = c.name
	}
	return a.countries[c.country][0], name
}

func (a *atlas) countryName(code string) string {
	for _, c := range a.countries {
		if c[0] == code {
			return c[1]
		}
	}
	return code
}

var openedAtlas struct {
	sync.Mutex
	*atlas
	timer *time.Timer
}

// atlas opens the list of places, and forgets it after a minute without use.
func (s *service) atlas() (*atlas, error) {
	o := &openedAtlas
	o.Lock()
	defer o.Unlock()
	if o.atlas == nil {
		a, err := openAtlas()
		if err != nil {
			return nil, err
		}
		o.atlas = a
		o.timer = time.AfterFunc(time.Minute, func() {
			o.Lock()
			defer o.Unlock()
			o.atlas = nil
		})
	}
	o.timer.Reset(time.Minute)
	return o.atlas, nil
}
