package metadata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWikidataSearchFallsBackWhenBusy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("action") {
		case "query":
			w.Write([]byte(`{"error":{"code":"cirrussearch-too-busy-error"}}`))
		case "wbsearchentities":
			w.Write([]byte(`{"search":[{"id":"Q1"},{"id":"Q2"}]}`))
		default:
			w.Write([]byte(`{"entities":{"Q1":{"id":"Q1","labels":{"en":{"value":"Heat"}},"claims":{"P31":[{"mainsnak":{"datavalue":{"value":{"id":"Q11424"}}}}]}},
				"Q2":{"id":"Q2","labels":{"en":{"value":"Heat"}}}}}`))
		}
	}))
	defer srv.Close()
	wd := &wikidata{client: srv.Client(), api: srv.URL, lang: "en"}
	got, err := wd.search(context.Background(), false, "Heat", 0)
	if err != nil || len(got) != 1 || got[0].ID != "Q1" {
		t.Fatalf("got %+v %v", got, err)
	}
}
