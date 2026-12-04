// Package netif picks the network interfaces SSDP should run on.
//
// Sending NOTIFY with the IP of a TUN or virtual adapter makes clients cache an
// unreachable LOCATION, so by default only "real" adapters with a private IPv4
// address are used. An explicit allow-list overrides the heuristics.
package netif

import (
	"net"
	"slices"
	"strings"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Iface is a usable interface with the IPv4 address SSDP advertises on it.
type Iface struct {
	net.Interface
	IP  net.IP
	Net *net.IPNet
}

// Skipped explains why an interface was not selected (for startup logs).
type Skipped struct {
	Name   string
	Addr   string
	Reason string
}

// Name fragments of adapters that are virtual / tunnels. Lower-case.
var virtualHints = []string{
	"vethernet", "virtual", "vmware", "vbox", "hyper-v", "wsl", "docker",
	"tailscale", "zerotier", "wintun", "wireguard", "nordlynx", "tun", "tap",
	"clash", "meta", "npcap", "loopback", "bluetooth",
}

// Select returns the interfaces to use. allow may contain interface names or
// IPv4 addresses; when non-empty only those are used and heuristics are skipped.
func Select(allow []string) ([]Iface, []Skipped, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, nil, err
	}
	var out []Iface
	var skipped []Skipped
	for _, ifc := range all {
		ip, ipnet := firstIPv4(ifc)
		addr := ""
		if ip != nil {
			addr = ip.String()
		}
		skip := func(reason string) { skipped = append(skipped, Skipped{ifc.Name, addr, reason}) }

		if ifc.Flags&net.FlagUp == 0 {
			continue // down adapters are noise in the log
		}
		if ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		if ip == nil {
			skip(i18n.T("没有 IPv4 地址", "no IPv4 address"))
			continue
		}
		if len(allow) > 0 {
			if slices.Contains(allow, ifc.Name) || slices.Contains(allow, addr) {
				if ifc.Flags&net.FlagMulticast == 0 {
					skip(i18n.T("不支持组播", "no multicast support"))
					continue
				}
				out = append(out, Iface{ifc, ip, ipnet})
			} else {
				skip(i18n.T("不在 interfaces 白名单里", "not in the interfaces allow-list"))
			}
			continue
		}
		if ifc.Flags&net.FlagMulticast == 0 {
			skip(i18n.T("不支持组播", "no multicast support"))
			continue
		}
		if !ip.IsPrivate() {
			skip(i18n.T("不是私有网段（如 Tailscale 的 100.x、公网 IP）", "not a private network (e.g. Tailscale 100.x or a public IP)"))
			continue
		}
		if h := virtualHint(ifc.Name); h != "" {
			skip(i18n.F("名字含 %q，判定为虚拟网卡/TUN", "name contains %q, treated as a virtual/TUN adapter", h))
			continue
		}
		out = append(out, Iface{ifc, ip, ipnet})
	}
	return out, skipped, nil
}

func virtualHint(name string) string {
	n := strings.ToLower(name)
	for _, h := range virtualHints {
		if strings.Contains(n, h) {
			return h
		}
	}
	return ""
}

func firstIPv4(ifc net.Interface) (net.IP, *net.IPNet) {
	addrs, err := ifc.Addrs()
	if err != nil {
		return nil, nil
	}
	var fallback *net.IPNet
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipnet.IP.To4()
		if ip4 == nil || ip4.IsLinkLocalUnicast() {
			continue
		}
		n := &net.IPNet{IP: ip4, Mask: ipnet.Mask[len(ipnet.Mask)-4:]}
		if ip4.IsPrivate() {
			return ip4, n
		}
		if fallback == nil {
			fallback = n
		}
	}
	if fallback != nil {
		return fallback.IP, fallback
	}
	return nil, nil
}

// ForPeer returns the interface whose subnet contains peer, or the interface
// that owns peer (a probe from this machine), or the first interface.
func ForPeer(ifaces []Iface, peer net.IP) (Iface, bool) {
	if len(ifaces) == 0 {
		return Iface{}, false
	}
	for _, i := range ifaces {
		if i.Net.Contains(peer) || i.IP.Equal(peer) {
			return i, true
		}
	}
	return ifaces[0], true
}
