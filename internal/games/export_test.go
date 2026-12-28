package games

// Point sends IGDB calls of the running module to a test server.
func Point(base string) {
	s := current.Load()
	s.igdbAPI, s.igdbAuth, s.igdbImages = base+"/igdb", base+"/token", base+"/images"
}
