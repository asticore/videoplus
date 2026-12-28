package music

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSubsonicAnswer(t *testing.T) {
	body := node{"artists": node{"index": []node{{"name": "A", "artist": []node{{"id": "1", "name": `A & "B"`}}}}}, "genre": node{"value": "Rock", "songCount": 2}}
	for _, format := range []string{"xml", "json"} {
		w := httptest.NewRecorder()
		r := &http.Request{Form: url.Values{"f": {format}}}
		if err := answer(w, r, "ok", body); err != nil {
			t.Fatal(err)
		}
		out := w.Body.String()
		want := `<index name="A"><artist id="1" name="A &amp; &#34;B&#34;"></artist></index>`
		if format == "json" {
			want = `"index":[{"artist":[{"id":"1","name":"A \u0026 \"B\""}],"name":"A"}]`
		} else if err := xml.Unmarshal(w.Body.Bytes(), new(struct{})); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, want) {
			t.Fatalf("%s answer is %s", format, out)
		}
		if format == "xml" && !strings.Contains(out, `<genre songCount="2">Rock</genre>`) {
			t.Fatalf("no text in %s", out)
		}
	}
}
