package castplus

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"time"
)

// OneHop is the pairing channel: the phone connects to TCP 62110 and sends
// "DMsg" frames (4-byte length, 4-byte sequence, JSON). The Cast+ module's
// messages are JSON strings nested twice:
//
//	{"moduleName":"...CastPlusDiscoveryModule","data":"{\"version\":\"1.0\",\"operType\":N,\"data\":\"...\"}"}
//
// operType 1 = handshake/confirmation, 2 = HiChain authentication,
// 3 = control port consultation.

const (
	oneHopPort       = 62110
	oneHopMaxBody    = 64 * 1024
	castPlusModule   = "com.huawei.android.airsharing+CastPlusDiscoveryModule"
	opHandshake      = 1
	opAuth           = 2
	opConsult        = 3
	helloTimeout     = 10 * time.Second
	pairingStepLimit = 60 * time.Second
)

type dmsg struct {
	seq     uint32
	op      int
	message string
}

type outerMsg struct {
	ModuleName string `json:"moduleName"`
	Data       string `json:"data"`
}

type innerMsg struct {
	Version  string `json:"version"`
	OperType int    `json:"operType"`
	Data     string `json:"data"`
}

func readDMsg(r io.Reader) (dmsg, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return dmsg{}, err
	}
	n := binary.BigEndian.Uint32(hdr[:4])
	if n == 0 || n > oneHopMaxBody {
		return dmsg{}, fmt.Errorf("invalid DMsg length %d", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return dmsg{}, err
	}
	if body[len(body)-1] == 0 {
		body = body[:len(body)-1]
	}
	var outer outerMsg
	if err := json.Unmarshal(body, &outer); err != nil {
		return dmsg{}, fmt.Errorf("DMsg: %w", err)
	}
	if outer.ModuleName != castPlusModule {
		return dmsg{}, fmt.Errorf("DMsg for module %q", outer.ModuleName)
	}
	var inner innerMsg
	if err := json.Unmarshal([]byte(outer.Data), &inner); err != nil {
		return dmsg{}, fmt.Errorf("DMsg data: %w", err)
	}
	if inner.Version != "1.0" {
		return dmsg{}, fmt.Errorf("DMsg version %q", inner.Version)
	}
	return dmsg{seq: binary.BigEndian.Uint32(hdr[4:]), op: inner.OperType, message: inner.Data}, nil
}

func writeDMsg(w io.Writer, seq uint32, op int, message string) error {
	inner := marshal(innerMsg{Version: "1.0", OperType: op, Data: message})
	body := []byte(marshal(outerMsg{ModuleName: castPlusModule, Data: inner}))
	frame := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	binary.BigEndian.PutUint32(frame[4:], seq)
	_, err := w.Write(append(frame, body...))
	return err
}

// helloMessage is the receiver's handshake reply. The kit version selects
// the compatibility profile the phone uses for the reference receiver.
func helloMessage(confirmed bool) string {
	return fmt.Sprintf(`{"productName":"GooDLNA","packageName":"com.whyun.goodlna",`+
		`"castpluskitVersionName":"castpluskit 1.0.0.305","handshakeResult":5,`+
		`"triggerType":0,"authMode":1,"isGenericTrusted":false,"isConfirmed":%t}`, confirmed)
}

// pairing is the result of a successful OneHop exchange.
type pairing struct {
	pake        *pake
	controlPort int
}

// pair runs the OneHop state machine on an accepted connection. showPIN is
// called once the PIN exists; the returned function dismisses it.
func pair(conn net.Conn, udid string, showPIN func(pin string) func()) (*pairing, error) {
	expect := func(timeout time.Duration, op int) (dmsg, error) {
		for {
			conn.SetReadDeadline(time.Now().Add(timeout))
			m, err := readDMsg(conn)
			if err != nil {
				return m, err
			}
			if m.op == op {
				return m, nil
			}
			// The reference ignores out-of-order messages (e.g. a repeated
			// handshake while it waits for the local confirmation).
		}
	}
	reply := func(seq uint32, op int, message string) error {
		conn.SetWriteDeadline(time.Now().Add(helloTimeout))
		return writeDMsg(conn, seq, op, message)
	}

	if _, err := expect(helloTimeout, opHandshake); err != nil {
		return nil, fmt.Errorf("handshake: %w", err)
	}
	if err := reply(1, opHandshake, helloMessage(false)); err != nil {
		return nil, err
	}
	// The reference waits for a key press here; the PIN on our screen is the
	// consent, so confirm right away (after the phone has shown its prompt).
	time.Sleep(300 * time.Millisecond)
	p, err := newPake()
	if err != nil {
		return nil, err
	}
	if err := reply(2, opHandshake, helloMessage(true)); err != nil {
		return nil, err
	}
	dismiss := showPIN(p.pin)
	defer dismiss()

	step := func(seq uint32, handle func(*authIn) (string, error)) error {
		m, err := expect(pairingStepLimit, opAuth)
		if err != nil {
			return err
		}
		var in authIn
		if err := json.Unmarshal([]byte(m.message), &in); err != nil {
			return fmt.Errorf("auth message: %w", err)
		}
		out, err := handle(&in)
		if err != nil {
			return err
		}
		return reply(seq, opAuth, out)
	}
	if err := step(3, p.start); err != nil {
		return nil, fmt.Errorf("pairing request: %w", err)
	}
	if err := step(4, p.verify); err != nil {
		return nil, fmt.Errorf("PIN check: %w", err)
	}
	if err := step(5, func(in *authIn) (string, error) { return p.exchange(in, udid) }); err != nil {
		return nil, fmt.Errorf("identity exchange: %w", err)
	}
	m, err := expect(pairingStepLimit, opConsult)
	if err != nil {
		return nil, fmt.Errorf("port consultation: %w", err)
	}
	port, err := p.readPort(m.message)
	if err != nil {
		return nil, fmt.Errorf("port consultation: %w", err)
	}
	if err := reply(6, opConsult, `{"consultResult":0,"isVirginSink":false}`); err != nil {
		return nil, err
	}
	return &pairing{pake: p, controlPort: port}, nil
}
