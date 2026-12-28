package update

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
)

var versionRE = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$`)

// Released says whether v is the version of a release, not of a development build.
func Released(v string) bool { return versionRE.MatchString(v) && v != "0.0.0-dev" }

// Newer says whether version a comes after version b. Both must be Released.
func Newer(a, b string) bool { return compare(a, b) > 0 }

func compare(a, b string) int {
	x, y := versionRE.FindStringSubmatch(a), versionRE.FindStringSubmatch(b)
	if x == nil || y == nil {
		return 0
	}
	for i := 1; i <= 3; i++ {
		if c := number(x[i], y[i]); c != 0 {
			return c
		}
	}
	p, q := x[4], y[4]
	if p == q {
		return 0
	}
	// 1.0.0 comes after 1.0.0-beta.1.
	if p == "" {
		return 1
	}
	if q == "" {
		return -1
	}
	ps, qs := strings.Split(p, "."), strings.Split(q, ".")
	for i := range min(len(ps), len(qs)) {
		if c := number(ps[i], qs[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(ps), len(qs))
}

func number(a, b string) int {
	m, errA := strconv.Atoi(a)
	n, errB := strconv.Atoi(b)
	if errA == nil && errB == nil {
		return cmp.Compare(m, n)
	}
	return cmp.Compare(a, b)
}
