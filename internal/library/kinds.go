package library

// Extensions lists the file types of a kind of library, or nothing while its
// module is off.
func (s *Service) Extensions(kind string) []string {
	if !s.kindEnabled(kind) {
		return nil
	}
	return s.kinds[kind].Extensions
}
