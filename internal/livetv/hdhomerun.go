package livetv

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"net/url"
	"strings"
	"time"
)

// Tuner is an HDHomeRun found on this network.
type Tuner struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	Tuners  int    `json:"tuners"`
}

type hdhrDevice struct {
	FriendlyName string `json:"FriendlyName"`
	DeviceID     string `json:"DeviceID"`
	TunerCount   int    `json:"TunerCount"`
	LineupURL    string `json:"LineupURL"`
}

func (s *service) hdhrJSON(ctx context.Context, address string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := s.download(ctx, address, "")
	if err != nil {
		return err
	}
	defer r.Close()
	if err := json.NewDecoder(r).Decode(out); err != nil {
		return errors.New("that device did not answer like an HDHomeRun")
	}
	return nil
}

func (s *service) readHDHomeRun(ctx context.Context, src *source, add func(entry) error) error {
	var d hdhrDevice
	if err := s.hdhrJSON(ctx, src.url+"/discover.json", &d); err != nil {
		return err
	}
	src.foundMax = d.TunerCount
	lineup := d.LineupURL
	if lineup == "" {
		lineup = src.url + "/lineup.json"
	}
	var list []struct {
		Number string `json:"GuideNumber"`
		Name   string `json:"GuideName"`
		Tags   string `json:"Tags"`
		DRM    loose  `json:"DRM"`
		URL    string `json:"URL"`
	}
	if err := s.hdhrJSON(ctx, lineup, &list); err != nil {
		return err
	}
	for _, c := range list {
		u, err := url.Parse(c.URL)
		if c.DRM.int() == 1 || strings.Contains(c.Tags, "drm") || err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			src.skipped++ // copy protected, so nothing but the maker's app can play it
			continue
		}
		if err := add(entry{Key: "n:" + c.Number, Name: c.Name, Number: c.Number, URL: c.URL, Group: "Aerial"}); err != nil {
			return err
		}
	}
	return nil
}

const (
	hdhrPort      = 65001
	hdhrAsk       = 0x0002
	hdhrAnswer    = 0x0003
	hdhrTagType   = 0x01
	hdhrTagID     = 0x02
	hdhrTagURL    = 0x2a
	hdhrTypeTuner = 1
)

// hdhrPacket frames a discovery message: type, length, content, checksum.
func hdhrPacket(kind uint16, content []byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, kind)
	b = binary.BigEndian.AppendUint16(b, uint16(len(content)))
	b = append(b, content...)
	return binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE(b))
}

func hdhrQuestion() []byte {
	return hdhrPacket(hdhrAsk, []byte{hdhrTagType, 4, 0, 0, 0, hdhrTypeTuner, hdhrTagID, 4, 0xff, 0xff, 0xff, 0xff})
}

// hdhrReply returns the address in a discovery answer, or "" when it has none.
func hdhrReply(b []byte) (address string, ok bool) {
	if len(b) < 8 || binary.BigEndian.Uint16(b) != hdhrAnswer {
		return "", false
	}
	n := int(binary.BigEndian.Uint16(b[2:]))
	if len(b) != n+8 || crc32.ChecksumIEEE(b[:n+4]) != binary.LittleEndian.Uint32(b[n+4:]) {
		return "", false
	}
	for c := b[4 : n+4]; len(c) >= 2; {
		tag, size := c[0], int(c[1])
		c = c[2:]
		if size&0x80 != 0 {
			if len(c) == 0 {
				return "", false
			}
			size = size&0x7f | int(c[0])<<7
			c = c[1:]
		}
		if size > len(c) {
			return "", false
		}
		if tag == hdhrTagURL {
			address = string(c[:size])
		}
		c = c[size:]
	}
	return address, true
}

// findTuners asks every device on the local networks.
func (s *service) findTuners(ctx context.Context) ([]Tuner, error) {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	for _, to := range broadcasts() {
		// A network that cannot be reached is not a reason to skip the others.
		_, _ = conn.WriteToUDP(hdhrQuestion(), &net.UDPAddr{IP: to, Port: hdhrPort})
	}
	if err := conn.SetReadDeadline(time.Now().Add(1500 * time.Millisecond)); err != nil {
		return nil, err
	}
	out, seen, buf := []Tuner{}, map[string]bool{}, make([]byte, 3074)
	for ctx.Err() == nil {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			break // the time is up
		}
		if _, ok := hdhrReply(buf[:n]); !ok || seen[from.IP.String()] {
			continue
		}
		seen[from.IP.String()] = true
		// The sender's address is used, so an answer cannot point elsewhere.
		t := Tuner{Address: "http://" + from.IP.String(), Name: "HDHomeRun"}
		var d hdhrDevice
		if err := s.hdhrJSON(ctx, t.Address+"/discover.json", &d); err != nil {
			continue
		}
		if t.Tuners = d.TunerCount; d.FriendlyName != "" {
			t.Name = fmt.Sprintf("%s %s", d.FriendlyName, d.DeviceID)
		}
		out = append(out, t)
	}
	return out, ctx.Err()
}

func broadcasts() []net.IP {
	out := []net.IP{net.IPv4bcast}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLoopback() {
			continue
		}
		ip, mask := n.IP.To4(), n.Mask
		if ip == nil || len(mask) != 4 {
			continue
		}
		b := make(net.IP, 4)
		for i := range b {
			b[i] = ip[i] | ^mask[i]
		}
		out = append(out, b)
	}
	return out
}
