package music

import "time"

// Point sends the calls to web services to a test server, without waiting.
func Point(base string) {
	online.brainz, online.covers, online.lyrics = base+"/mb", base+"/caa", base+"/lrc"
	brainzEvery = time.Millisecond
}
