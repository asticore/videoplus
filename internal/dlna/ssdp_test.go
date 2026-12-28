package dlna

import "testing"

func TestSearch(t *testing.T) {
	ask := func(st string) []string {
		return search("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nST: "+st+"\r\n\r\n", "abc")
	}
	if got := ask(deviceType); len(got) != 1 || got[0] != deviceType {
		t.Errorf("device: %v", got)
	}
	if got := ask("ssdp:all"); len(got) != 5 {
		t.Errorf("all: %v", got)
	}
	if got := ask("urn:schemas-upnp-org:device:Printer:1"); got != nil {
		t.Errorf("printer: %v", got)
	}
	if got := search("NOTIFY * HTTP/1.1\r\nST: ssdp:all\r\n\r\n", "abc"); got != nil {
		t.Errorf("notify: %v", got)
	}
}
