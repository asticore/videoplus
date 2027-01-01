package indexer

import (
	"bytes"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// Hash returns the info hash of a torrent file or magnet link, in lower case.
func (f File) Hash() (string, error) {
	if f.Magnet != "" {
		u, err := url.Parse(f.Magnet)
		if err != nil {
			return "", errors.New("the magnet link is not valid")
		}
		for _, xt := range u.Query()["xt"] {
			h, ok := strings.CutPrefix(xt, "urn:btih:")
			if !ok {
				continue
			}
			if len(h) == 32 {
				raw, err := base32.StdEncoding.DecodeString(strings.ToUpper(h))
				if err != nil {
					return "", errors.New("the magnet link is not valid")
				}
				h = hex.EncodeToString(raw)
			}
			if len(h) == 40 {
				return strings.ToLower(h), nil
			}
		}
		return "", errors.New("the magnet link has no info hash")
	}
	bad := errors.New("the torrent file is damaged")
	if len(f.Data) == 0 || f.Data[0] != 'd' {
		return "", bad
	}
	at := 1
	for at < len(f.Data) && f.Data[at] != 'e' {
		key, next, ok := bstring(f.Data, at)
		if !ok {
			return "", bad
		}
		end, ok := skip(f.Data, next, 0)
		if !ok {
			return "", bad
		}
		if key == "info" {
			sum := sha1.Sum(f.Data[next:end])
			return hex.EncodeToString(sum[:]), nil
		}
		at = end
	}
	return "", bad
}

func bstring(b []byte, at int) (string, int, bool) {
	i := at
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	if i == at || i >= len(b) || b[i] != ':' {
		return "", 0, false
	}
	n, err := strconv.Atoi(string(b[at:i]))
	if err != nil || n < 0 || n > len(b)-i-1 {
		return "", 0, false
	}
	return string(b[i+1 : i+1+n]), i + 1 + n, true
}

// skip returns where the bencoded value at a position ends.
func skip(b []byte, at, depth int) (int, bool) {
	if at >= len(b) || depth > 100 {
		return 0, false
	}
	switch b[at] {
	case 'i':
		for i := at + 1; i < len(b); i++ {
			if b[i] == 'e' {
				return i + 1, true
			}
		}
		return 0, false
	case 'l', 'd':
		at++
		for at < len(b) && b[at] != 'e' {
			end, ok := skip(b, at, depth+1)
			if !ok {
				return 0, false
			}
			at = end
		}
		return at + 1, at < len(b)
	}
	_, end, ok := bstring(b, at)
	return end, ok
}

// Names lists the files in a torrent. A magnet link does not say.
func (f File) Names() []string {
	if f.Magnet != "" || !bytes.HasPrefix(f.Data, []byte("d")) {
		return nil
	}
	mi, err := metainfo.Load(bytes.NewReader(f.Data))
	if err != nil {
		return nil
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return nil
	}
	out := []string{}
	for _, x := range info.UpvertedFiles() {
		out = append(out, x.DisplayPath(&info))
	}
	return out
}
