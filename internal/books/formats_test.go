package books

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"github.com/asticore/videoplus/internal/mail"
	"testing"
)

func TestGuess(t *testing.T) {
	author, _, _ := guess("/b", "Author/Title.epub", false, false)
	_, series, n := guess("/c", "Berserk/Berserk v12.cbz", false, false)
	book, _, _ := guess("/a", "Author/Book/CD 1/01.mp3", true, true)
	if author != "Author" || series != "Berserk" || n != 12 || book != "Author" {
		t.Fatal(author, series, n, book)
	}
}

func TestKOHash(t *testing.T) {
	// KOReader reads 1 kB at 0, 1k, 4k, 16k and so on.
	data := bytes.Repeat([]byte("abcdefg"), 1000)
	got, err := koHash(bytes.NewReader(data))
	want := md5.Sum(bytes.Join([][]byte{data[:1024], data[1024:2048], data[4096:5120]}, nil))
	if err != nil || got != hex.EncodeToString(want[:]) {
		t.Fatal(got, err)
	}
}

func TestAddress(t *testing.T) {
	for _, bad := range []string{"x", "a@b.com\r\nBcc: c@d.com", "Name <a@b.com>"} {
		if _, err := mail.Address(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}
