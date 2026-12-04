package ssdp

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/ipv4"

	"github.com/whyun-studio/goodlna/internal/netif"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Response is one reply to an M-SEARCH.
type Response struct {
	Iface    string // interface the search went out on
	From     string
	Location string
	Server   string
	ST       string
	USN      string
}

// Search sends an M-SEARCH for st out of every interface and collects replies
// until wait elapses. Each probe uses its own ephemeral-port socket: replies are
// unicast back to the probe's source port, so a probe sent from port 1900 could
// have its answers delivered to Windows' SSDPSRV instead of us.
func Search(ctx context.Context, ifaces []netif.Iface, st string, wait time.Duration) ([]Response, error) {
	mx := max(1, int(wait/time.Second))
	msg := []byte("M-SEARCH * HTTP/1.1\r\n" +
		"HOST: " + Addr + "\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		fmt.Sprintf("MX: %d\r\n", mx) +
		"ST: " + st + "\r\n" +
		"USER-AGENT: goodlna-discover UPnP/1.0\r\n" +
		"\r\n")

	type result struct {
		rs  []Response
		err error
	}
	ch := make(chan result, len(ifaces))
	for _, ifc := range ifaces {
		go func() {
			rs, err := searchOne(ctx, ifc, msg, wait)
			ch <- result{rs, err}
		}()
	}
	var all []Response
	var firstErr error
	seen := map[string]bool{}
	for range ifaces {
		r := <-ch
		if r.err != nil && firstErr == nil {
			firstErr = r.err
		}
		for _, x := range r.rs {
			k := x.Iface + "|" + x.USN + "|" + x.Location
			if !seen[k] {
				seen[k] = true
				all = append(all, x)
			}
		}
	}
	if len(all) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return all, nil
}

func searchOne(ctx context.Context, ifc netif.Iface, msg []byte, wait time.Duration) ([]Response, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ifc.IP, Port: 0})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	pc := ipv4.NewPacketConn(c)
	if err := pc.SetMulticastInterface(&ifc.Interface); err != nil {
		return nil, err
	}
	_ = pc.SetMulticastTTL(2)
	_ = pc.SetMulticastLoopback(true)

	dst := &net.UDPAddr{IP: groupIP, Port: Port}
	// Send twice: UDP may drop one.
	for i := 0; i < 2; i++ {
		if _, err := pc.WriteTo(msg, nil, dst); err != nil {
			return nil, i18n.E("%s: 发送 M-SEARCH 失败: %w", "%s: sending M-SEARCH failed: %w", ifc.Name, err)
		}
	}

	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.SetReadDeadline(deadline)
	var out []Response
	buf := make([]byte, 4096)
	for {
		n, src, err := c.ReadFromUDP(buf)
		if err != nil {
			break // deadline
		}
		resp, err := http.ReadResponse(bufio.NewReader(strings.NewReader(string(buf[:n]))), nil)
		if err != nil {
			continue
		}
		resp.Body.Close()
		out = append(out, Response{
			Iface:    ifc.Name,
			From:     src.String(),
			Location: resp.Header.Get("LOCATION"),
			Server:   resp.Header.Get("SERVER"),
			ST:       resp.Header.Get("ST"),
			USN:      resp.Header.Get("USN"),
		})
	}
	return out, nil
}
