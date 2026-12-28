package auth

import (
	"testing"
	"time"
)

// The RFC 6238 test secret and times, cut to 6 digits.
func TestTOTPCodes(t *testing.T) {
	key := []byte("12345678901234567890")
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 2000000000: "279037"} {
		step, ok := matchStep(key, want, 0, time.Unix(at, 0))
		if !ok {
			t.Errorf("at %d: %s refused", at, want)
		}
		if _, ok := matchStep(key, want, step, time.Unix(at, 0)); ok {
			t.Errorf("at %d: %s worked twice", at, want)
		}
	}
}
