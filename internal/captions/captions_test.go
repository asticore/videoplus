package captions

import (
	"testing"
	"time"
)

func TestShift(t *testing.T) {
	got := shift("WEBVTT\r\n\r\n00:01.500 --> 00:02.000\r\nHi at 10:00.000\r\n", 20*time.Minute)
	want := "00:20:01.500 --> 00:20:02.000\nHi at 10:00.000"
	if got != want {
		t.Fatalf("got %q", got)
	}
}
