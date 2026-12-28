package dlna

// Televisions find the server with SSDP: they ask on a multicast address, and
// the server also says that it is there every few minutes.

import (
	"context"
	"net"
	"strings"
	"time"
)

var group = &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}

// search returns the service types to answer a discovery request with.
func search(message, uuid string) []string {
	head, rest, _ := strings.Cut(message, "\r\n")
	if !strings.HasPrefix(head, "M-SEARCH ") {
		return nil
	}
	all := []string{"upnp:rootdevice", "uuid:" + uuid, deviceType, directory, connections}
	for _, line := range strings.Split(rest, "\r\n") {
		name, value, _ := strings.Cut(line, ":")
		if !strings.EqualFold(name, "ST") {
			continue
		}
		value = strings.TrimSpace(value)
		for _, t := range all {
			if value == t {
				return []string{t}
			}
		}
		if value == "ssdp:all" {
			return all
		}
	}
	return nil
}

// location is the address of the device description, as seen from a peer.
func location(peer *net.UDPAddr, port string) string {
	// Connecting a UDP socket sends nothing. It only picks the network card.
	c, err := net.DialUDP("udp4", nil, peer)
	if err != nil {
		return ""
	}
	defer c.Close()
	return "http://" + net.JoinHostPort(c.LocalAddr().(*net.UDPAddr).IP.String(), port) + "/api/dlna/device.xml"
}

func usn(uuid, t string) string {
	if strings.HasPrefix(t, "uuid:") {
		return t
	}
	return "uuid:" + uuid + "::" + t
}

func (s *service) announce(ctx context.Context) error {
	uuid, err := s.uuid(ctx)
	if err != nil {
		return err
	}
	_, port, err := net.SplitHostPort(s.Config.Addr)
	if err != nil {
		return err
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, group)
	if err != nil {
		s.Log.Warn("televisions cannot find the server: could not listen for them", "error", err)
		return nil
	}
	defer conn.Close()

	notify := func(kind string) {
		to := location(group, port)
		if to == "" {
			return
		}
		for _, t := range []string{"upnp:rootdevice", "uuid:" + uuid, deviceType, directory, connections} {
			_, _ = conn.WriteToUDP([]byte("NOTIFY * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nNT: "+t+"\r\nNTS: ssdp:"+kind+
				"\r\nUSN: "+usn(uuid, t)+"\r\nLOCATION: "+to+"\r\nCACHE-CONTROL: max-age=1800\r\nSERVER: VideoPlus UPnP/1.0\r\n\r\n"), group)
		}
	}
	go func() {
		tick := time.NewTicker(10 * time.Minute)
		defer tick.Stop()
		notify("alive")
		for {
			select {
			case <-ctx.Done():
				notify("byebye")
				conn.Close()
				return
			case <-tick.C:
				notify("alive")
			}
		}
	}()
	buf := make([]byte, 2048)
	for {
		n, peer, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		// Only neighbours get an answer, so the server cannot be used to flood others.
		if !peer.IP.IsPrivate() && !peer.IP.IsLinkLocalUnicast() {
			continue
		}
		for _, t := range search(string(buf[:n]), uuid) {
			if to := location(peer, port); to != "" {
				_, _ = conn.WriteToUDP([]byte("HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\nLOCATION: "+to+
					"\r\nSERVER: VideoPlus UPnP/1.0\r\nST: "+t+"\r\nUSN: "+usn(uuid, t)+"\r\n\r\n"), peer)
			}
		}
	}
}
