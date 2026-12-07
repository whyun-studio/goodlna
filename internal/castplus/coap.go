package castplus

import (
	"encoding/binary"
	"encoding/json"
	"errors"
)

// Discovery runs over CoAP (RFC 7252) on UDP 5684, in the shape of
// OpenHarmony's nstackx "dfinder" mini backend: a POST to /device_discover
// whose payload is a NUL-terminated JSON device record.

const (
	coapPort = 5684

	coapCon = 0
	coapNon = 1
	coapAck = 2

	coapPost    = 0x02 // 0.02
	coapCreated = 0x41 // 2.01

	optURIHost = 3
	optURIPath = 11

	discoverPath = "device_discover"
)

type coapOption struct {
	Num   uint16
	Value []byte
}

type coapMsg struct {
	Type    uint8
	Code    uint8
	MsgID   uint16
	Token   []byte
	Options []coapOption // ascending Num
	Payload []byte
}

func appendOptionNibble(v int) (byte, []byte) {
	switch {
	case v < 13:
		return byte(v), nil
	case v < 269:
		return 13, []byte{byte(v - 13)}
	default:
		v -= 269
		return 14, []byte{byte(v >> 8), byte(v)}
	}
}

func (m *coapMsg) marshal() []byte {
	b := []byte{0x40 | m.Type<<4 | byte(len(m.Token)&0x0f), m.Code, byte(m.MsgID >> 8), byte(m.MsgID)}
	b = append(b, m.Token...)
	prev := uint16(0)
	for _, o := range m.Options {
		d, dext := appendOptionNibble(int(o.Num - prev))
		l, lext := appendOptionNibble(len(o.Value))
		prev = o.Num
		b = append(b, d<<4|l)
		b = append(b, dext...)
		b = append(b, lext...)
		b = append(b, o.Value...)
	}
	if len(m.Payload) > 0 {
		b = append(b, 0xff)
		b = append(b, m.Payload...)
	}
	return b
}

var errCoap = errors.New("malformed CoAP message")

func readOptionNibble(n byte, b []byte) (int, []byte, error) {
	switch {
	case n < 13:
		return int(n), b, nil
	case n == 13:
		if len(b) < 1 {
			return 0, nil, errCoap
		}
		return int(b[0]) + 13, b[1:], nil
	case n == 14:
		if len(b) < 2 {
			return 0, nil, errCoap
		}
		return int(binary.BigEndian.Uint16(b)) + 269, b[2:], nil
	default:
		return 0, nil, errCoap
	}
}

func parseCoap(b []byte) (*coapMsg, error) {
	if len(b) < 4 || b[0]>>6 != 1 {
		return nil, errCoap
	}
	m := &coapMsg{Type: b[0] >> 4 & 3, Code: b[1], MsgID: binary.BigEndian.Uint16(b[2:])}
	tkl := int(b[0] & 0x0f)
	b = b[4:]
	if tkl > 8 || len(b) < tkl {
		return nil, errCoap
	}
	m.Token, b = b[:tkl], b[tkl:]
	num := 0
	for len(b) > 0 && b[0] != 0xff {
		h := b[0]
		b = b[1:]
		var d, l int
		var err error
		if d, b, err = readOptionNibble(h>>4, b); err != nil {
			return nil, err
		}
		if l, b, err = readOptionNibble(h&0x0f, b); err != nil {
			return nil, err
		}
		if len(b) < l {
			return nil, errCoap
		}
		num += d
		m.Options = append(m.Options, coapOption{Num: uint16(num), Value: b[:l]})
		b = b[l:]
	}
	if len(b) > 0 { // 0xff marker
		m.Payload = b[1:]
	}
	return m, nil
}

func (m *coapMsg) option(num uint16) (string, bool) {
	for _, o := range m.Options {
		if o.Num == num {
			return string(o.Value), true
		}
	}
	return "", false
}

// deviceRecord is the dfinder JSON payload. Field order matches what nstackx
// prints (cJSON keeps insertion order); the phone is not known to care, but
// staying byte-identical to the reference keeps captures comparable.
type deviceRecord struct {
	DeviceID         string   `json:"deviceId"`
	DeviceName       string   `json:"devicename"`
	Type             int      `json:"type"`
	Mode             int      `json:"mode"`
	DeviceHash       string   `json:"deviceHash"`
	ServiceData      string   `json:"serviceData"`
	WlanIP           string   `json:"wlanIp"`
	CapabilityBitmap []uint32 `json:"capabilityBitmap,omitempty"`
	BType            int      `json:"bType"`
	BData            string   `json:"bData"`
	SeqNo            int      `json:"seqNo"`
	CoapURI          string   `json:"coapUri,omitempty"` // only in broadcasts
}

// peerRecord is what we read from other devices' records.
type peerRecord struct {
	DeviceID   string  `json:"deviceId"`
	DeviceName string  `json:"devicename"`
	Type       int     `json:"type"`
	Mode       *int    `json:"mode"`
	WlanIP     string  `json:"wlanIp"`
	BType      int     `json:"bType"`
	CoapURI    *string `json:"coapUri"`
}

// dfinder modes (nstackx_device.h).
const (
	modeDiscover         = 1
	modePublishUpline    = 2
	modePublishOffline   = 3
	modePublishProactive = 10
)

// Values a Huawei Cast+ sink registers (com.huawei.hisight.b.a):
// capability bit 3 = castPlus service; service data is DeviceInfo.capability
// as a decimal string, 32 = HW_CAST_MIRROR; device type 46 = TV.
const (
	castPlusCapability = 8
	castPlusMirror     = "32"
	deviceTypeTV       = 46
)

func encodeRecord(r deviceRecord) []byte {
	return append([]byte(marshal(r)), 0) // nstackx sends strlen+1
}

func decodeRecord(b []byte) (peerRecord, error) {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	var r peerRecord
	if err := json.Unmarshal(b, &r); err != nil {
		return r, err
	}
	if r.DeviceID == "" || r.DeviceName == "" {
		return r, errCoap
	}
	return r, nil
}
