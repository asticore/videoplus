package db

import (
	"database/sql/driver"
	"strconv"
	"strings"

	"modernc.org/sqlite"
)

// ages are the certificates that are not just a number.
var ages = map[string]int64{
	"G": 0, "TV-G": 0, "TV-Y": 0, "U": 0, "UC": 0, "E": 0, "AL": 0, "ALL": 0, "TV-Y7": 7, "TV-Y7-FV": 7,
	"PG": 10, "TV-PG": 10, "PG-13": 13, "TV-14": 14, "M": 15, "R": 17, "NC-17": 18, "TV-MA": 18, "X": 18, "XXX": 18,
}

// Age is the youngest age a certificate such as "PG-13", "12A" or "FSK 16" is
// for, or -1 when it is not known.
func Age(rating string) int64 {
	r := strings.ToUpper(strings.TrimSpace(rating))
	if n, ok := ages[r]; ok {
		return n
	}
	start := strings.IndexFunc(r, func(c rune) bool { return c >= '0' && c <= '9' })
	if start < 0 {
		return -1
	}
	end := start
	for end < len(r) && r[end] >= '0' && r[end] <= '9' {
		end++
	}
	n, err := strconv.ParseInt(r[start:end], 10, 64)
	if err != nil || n > 21 {
		return -1
	}
	return n
}

// age_of is Age for use in queries.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("age_of", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		s, _ := args[0].(string)
		return Age(s), nil
	})
}
