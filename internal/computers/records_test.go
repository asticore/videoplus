package computers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestWriteRecord(t *testing.T) {
	var wrote []string
	kind := ""
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/update" {
			wrote = append(wrote, r.URL.RawQuery)
			w.Write([]byte("OK"))
			return
		}
		var result any = []any{}
		switch {
		case r.URL.Path == "/zones" && r.URL.Query().Get("name") == "example.com":
			result = []map[string]string{{"id": "z"}}
		case r.URL.Path == "/zones/z/dns_records" && r.Method == "GET" && kind != "":
			result = []map[string]string{{"id": "r", "type": kind}}
		case r.Method != "GET":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["proxied"] != false {
				t.Error("the record must not be proxied")
			}
			wrote = append(wrote, r.Method+" "+r.URL.Path)
			result = nil
		}
		json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer fake.Close()
	cloudflareAPI, duckdnsAPI = fake.URL, fake.URL+"/update"
	ip := netip.MustParseAddr("203.0.113.5")
	cf := savedRecord{Provider: "cloudflare", Domain: "media.example.com", Token: "t"}

	if err := writeRecord(t.Context(), cf, ip); err != nil {
		t.Fatal(err)
	}
	kind = "A"
	if err := writeRecord(t.Context(), cf, ip); err != nil {
		t.Fatal(err)
	}
	kind = "CNAME" // such as a tunnel's
	if err := writeRecord(t.Context(), cf, ip); err == nil || !strings.Contains(err.Error(), "CNAME") {
		t.Fatalf("a record of another type must be left alone: %v", err)
	}
	if err := writeRecord(t.Context(), savedRecord{Provider: "duckdns", Domain: "me.duckdns.org", Token: "t"}, ip); err != nil {
		t.Fatal(err)
	}
	want := "POST /zones/z/dns_records,PATCH /zones/z/dns_records/r,domains=me&ip=203.0.113.5&token=t"
	if got := strings.Join(wrote, ","); got != want {
		t.Fatalf("wrote %s", got)
	}
}
