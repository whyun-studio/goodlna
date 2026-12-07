package castplus

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
	"github.com/whyun-studio/goodlna/internal/netif"
)

// advertiseInterval: nstackx sends a 12-packet burst (~6 s) per
// StartDeviceFind and the probe re-armed it back to back, which amounts to
// one or two packets a second. A steady half second keeps us listed.
const advertiseInterval = 500 * time.Millisecond

// discovery broadcasts our device record and answers phones' records.
type discovery struct {
	log    *slog.Logger
	name   string
	udid   string
	ifaces []netif.Iface
	conn   *net.UDPConn

	mu    sync.Mutex
	msgID uint16
	peers map[string]string // phone IPv4 -> device name
}

func newDiscovery(name, udid string, ifaces []netif.Iface, log *slog.Logger) (*discovery, error) {
	lc := net.ListenConfig{Control: reuseAddr}
	pc, err := lc.ListenPacket(context.Background(), "udp4", ":"+strconv.Itoa(coapPort))
	if err != nil {
		return nil, i18n.E("屏幕镜像：无法监听 UDP %d: %w", "screen mirroring: cannot listen on UDP %d: %w", coapPort, err)
	}
	return &discovery{
		log: log, name: name, udid: udid, ifaces: ifaces, conn: pc.(*net.UDPConn),
		msgID: uint16(time.Now().UnixNano()), peers: map[string]string{},
	}, nil
}

func (d *discovery) deviceID() string {
	b, _ := json.Marshal(map[string]string{"UDID": d.udid})
	return string(b)
}

func (d *discovery) record(ip net.IP, broadcast bool, bType int) deviceRecord {
	r := deviceRecord{
		DeviceID: d.deviceID(), DeviceName: d.name, Type: deviceTypeTV, Mode: modeDiscover,
		ServiceData: castPlusMirror, WlanIP: ip.String(), CapabilityBitmap: []uint32{castPlusCapability},
		BType: bType,
	}
	if broadcast {
		r.CoapURI = "coap://" + ip.String() + "/" + discoverPath
	}
	return r
}

func (d *discovery) nextID() uint16 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.msgID++
	if d.msgID == 0 {
		d.msgID++
	}
	return d.msgID
}

func broadcastAddr(n *net.IPNet) net.IP {
	ip := n.IP.To4()
	mask := n.Mask
	if ip == nil || len(mask) != 4 {
		return nil
	}
	out := make(net.IP, 4)
	for i := range out {
		out[i] = ip[i] | ^mask[i]
	}
	return out
}

func (d *discovery) send(to net.IP, m *coapMsg) {
	if _, err := d.conn.WriteToUDP(m.marshal(), &net.UDPAddr{IP: to, Port: coapPort}); err != nil {
		d.log.Debug("castplus: CoAP send failed", "to", to, "err", err)
	}
}

func (d *discovery) advertise() {
	for _, ifc := range d.ifaces {
		bc := broadcastAddr(ifc.Net)
		if bc == nil {
			continue
		}
		d.send(bc, &coapMsg{
			Type: coapNon, Code: coapPost, MsgID: d.nextID(),
			Options: []coapOption{{optURIHost, []byte(bc.String())}, {optURIPath, []byte(discoverPath)}},
			Payload: encodeRecord(d.record(ifc.IP, true, 0)),
		})
	}
}

func (d *discovery) isLocal(ip net.IP) bool {
	for _, ifc := range d.ifaces {
		if ifc.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// handle mirrors HndPostServiceDiscover: a broadcast record (it carries
// coapUri) is answered with a unicast CON POST of ours, a unicast record
// with an empty 2.01 ACK.
func (d *discovery) handle(from *net.UDPAddr, b []byte) {
	if d.isLocal(from.IP) {
		return
	}
	m, err := parseCoap(b)
	if err != nil || m.Code != coapPost {
		return
	}
	if p, _ := m.option(optURIPath); p != discoverPath {
		return
	}
	r, err := decodeRecord(m.Payload)
	if err != nil {
		return
	}
	ip := from.IP.To4()
	if wip := net.ParseIP(r.WlanIP).To4(); wip != nil {
		ip = wip
	}
	d.mu.Lock()
	if _, seen := d.peers[ip.String()]; !seen {
		d.log.Debug("castplus: peer discovered", "name", r.DeviceName, "ip", ip, "type", r.Type)
	}
	d.peers[ip.String()] = r.DeviceName
	d.mu.Unlock()

	if r.Mode != nil && (*r.Mode == modePublishUpline || *r.Mode == modePublishOffline || *r.Mode == modePublishProactive) {
		return
	}
	ifc, _ := netif.ForPeer(d.ifaces, ip)
	if r.CoapURI != nil {
		d.send(ip, &coapMsg{
			Type: coapCon, Code: coapPost, MsgID: d.nextID(),
			Options: []coapOption{{optURIHost, []byte(ip.String())}, {optURIPath, []byte(discoverPath)}},
			Payload: encodeRecord(d.record(ifc.IP, false, r.BType)),
		})
	} else if m.Type == coapCon {
		d.send(from.IP, &coapMsg{
			Type: coapAck, Code: coapCreated, MsgID: m.MsgID,
		})
	}
}

// peerName returns the device name a phone announced, if we heard it.
func (d *discovery) peerName(ip net.IP) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.peers[ip.String()]
}

func (d *discovery) run(ctx context.Context) {
	go func() {
		<-ctx.Done()
		d.conn.Close()
	}()
	go func() {
		t := time.NewTicker(advertiseInterval)
		defer t.Stop()
		for {
			d.advertise()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	buf := make([]byte, 2048)
	for {
		n, from, err := d.conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			d.log.Debug("castplus: CoAP read failed", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		d.handle(from, buf[:n])
	}
}
