package jellyfin

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"time"
)

// discover answers apps that look for a server on the home network. They send
// "Who is JellyfinServer?" to every computer.
func (s *service) discover(ctx context.Context) error {
	_, port, err := net.SplitHostPort(s.Config.Addr)
	if err != nil || port == "0" {
		<-ctx.Done()
		return nil
	}
	var lc net.ListenConfig
	conn, err := lc.ListenPacket(ctx, "udp4", ":7359")
	if err != nil {
		// Usually a real Jellyfin on the same computer. Typing the address still works.
		s.Log.Info("apps cannot find this server by themselves, so type its address in the app", "reason", err)
		<-ctx.Done()
		return nil
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	defer conn.Close()
	buf := make([]byte, 256)
	for {
		n, from, err := conn.ReadFrom(buf)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			// Windows reports an error when an earlier reply was refused.
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		if !strings.Contains(strings.ToLower(string(buf[:n])), "who is jellyfinserver") {
			continue
		}
		// Which of our addresses that device can reach.
		probe, err := net.Dial("udp4", from.String())
		if err != nil {
			continue
		}
		host, _, _ := net.SplitHostPort(probe.LocalAddr().String())
		probe.Close()
		reply, err := json.Marshal(object{"Address": "http://" + net.JoinHostPort(host, port), "Id": s.serverID, "Name": serverName, "EndpointAddress": nil})
		if err != nil {
			return err
		}
		if _, err := conn.WriteTo(reply, from); err != nil {
			s.Log.Debug("could not answer an app that is looking for servers", "error", err)
		}
	}
}
