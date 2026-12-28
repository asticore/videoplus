package arr

import "time"

// Point sends the calls to web services to a test server and speeds up the queue.
func Point(base string) {
	online = services{base + "/tmdb", base + "/tvmaze", base + "/telegram", base + "/pushover", base + "/trakt", base + "/anilist", base + "/mal", base + "/guides.tar.gz", base + "/subs", base + "/plextv"}
	pollEvery, settle = 50*time.Millisecond, time.Millisecond
}
