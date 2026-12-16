package castplus

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

// The first discovery packet captured from the C reference (VERIFY.md).
const refDiscover = "500200013d003139322e3136382e362e3235358d026465766963655f646973636f766572ff7b226465766963654964223a2230313233343536373839616263646566303132333435363738396162636465663031323334353637383961626364656630313233343536373839616263646566222c226465766963656e616d65223a22436f6c6150726f6265222c2274797065223a34362c226d6f6465223a312c2264657669636548617368223a22222c227365727669636544617461223a223332222c22776c616e4970223a223139322e3136382e362e323236222c226361706162696c6974794269746d6170223a5b385d2c226254797065223a302c226244617461223a22222c227365714e6f223a302c22636f6170557269223a22636f61703a2f2f3139322e3136382e362e3232362f6465766963655f646973636f766572227d00"

func TestDiscoveryPacketMatchesReference(t *testing.T) {
	r := deviceRecord{
		DeviceID: strings.Repeat("0123456789abcdef", 4), DeviceName: "ColaProbe", Type: deviceTypeTV,
		Mode: modeDiscover, ServiceData: castPlusMirror, WlanIP: "192.168.6.226",
		CapabilityBitmap: []uint32{castPlusCapability}, CoapURI: "coap://192.168.6.226/device_discover",
	}
	m := coapMsg{Type: coapNon, Code: coapPost, MsgID: 1,
		Options: []coapOption{{optURIHost, []byte("192.168.6.255")}, {optURIPath, []byte(discoverPath)}},
		Payload: encodeRecord(r)}
	got := hex.EncodeToString(m.marshal())
	if got != refDiscover {
		t.Fatalf("packet differs\n got %s\nwant %s", got, refDiscover)
	}
	back, err := parseCoap(m.marshal())
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := back.option(optURIHost); h != "192.168.6.255" {
		t.Fatalf("Uri-Host %q", h)
	}
	pr, err := decodeRecord(back.Payload)
	if err != nil || pr.DeviceName != "ColaProbe" || pr.CoapURI == nil {
		t.Fatalf("decode: %+v %v", pr, err)
	}
}

func TestModpIsSafePrime(t *testing.T) {
	if modp3072 == nil || modp3072.BitLen() != 3072 || !modp3072.ProbablyPrime(20) {
		t.Fatal("RFC 3526 prime is wrong")
	}
	q := new(big.Int).Rsh(new(big.Int).Sub(modp3072, big.NewInt(1)), 1)
	if !q.ProbablyPrime(20) {
		t.Fatal("(p-1)/2 is not prime")
	}
}

func hkdf32(t *testing.T, p *pake, secret []byte, info string) []byte {
	b, err := p.derive(secret, info)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// phone plays the source side of HiChain, written from the same reference.
func TestPairingWithSimulatedPhone(t *testing.T) {
	sink, err := newPake()
	if err != nil {
		t.Fatal(err)
	}
	var in authIn
	json.Unmarshal([]byte(`{"message":1,"payload":{"operationCode":1,"version":{"currentVersion":"1.0.0","minVersion":"1.0.0"}}}`), &in)
	out, err := sink.start(&in)
	if err != nil {
		t.Fatal(err)
	}
	var sr startReply
	if err := json.Unmarshal([]byte(out), &sr); err != nil || sr.Message != 32769 {
		t.Fatalf("start reply %s", out)
	}
	salt, _ := hex.DecodeString(sr.Payload.Salt)
	sinkChallenge, _ := hex.DecodeString(sr.Payload.Challenge)
	sinkPub, _ := hex.DecodeString(sr.Payload.Epk)

	// Phone: same PIN, its own exponent.
	phone := &pake{pin: sink.pin}
	copy(phone.salt[:], salt)
	rand.Read(phone.exponent[:])
	rand.Read(phone.challenge[:])
	phonePub, err := phone.publicValue()
	if err != nil {
		t.Fatal(err)
	}
	shared := padded(new(big.Int).Exp(new(big.Int).SetBytes(sinkPub), new(big.Int).SetBytes(phone.exponent[:]), modp3072))
	key := hkdf32(t, phone, shared, "hichain_speke_sessionkey_info")

	in = authIn{Message: 2}
	in.Payload.Epk = hex.EncodeToString(phonePub)
	in.Payload.Challenge = hex.EncodeToString(phone.challenge[:])
	in.Payload.KcfData = hex.EncodeToString(proof(key, phone.challenge[:], sinkChallenge))
	out, err = sink.verify(&in)
	if err != nil {
		t.Fatal(err)
	}
	var kr kcfReply
	json.Unmarshal([]byte(out), &kr)
	if kr.Message != 32770 || kr.Payload.KcfData != hex.EncodeToString(proof(key, sinkChallenge, phone.challenge[:])) {
		t.Fatalf("sink proof %s", out)
	}
	svc := hkdf32(t, phone, key[:16], "hichain_return_key")[:16]
	if !bytes.Equal(svc, sink.serviceKey[:]) {
		t.Fatal("service keys differ")
	}

	// Identity exchange.
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	js := []byte(`{"authId":"` + hex.EncodeToString([]byte("PHONE")) + `","authPk":"` + hex.EncodeToString(pub) + `"}`)
	plain := append(js, ed25519.Sign(priv, identityDigest(phone.challenge[:], sinkChallenge, js))...)
	block, _ := aes.NewCipher(key[:16])
	aead, _ := cipher.NewGCM(block)
	nonce := make([]byte, 12)
	rand.Read(nonce)
	in = authIn{Message: 3}
	in.Payload.ExAuthInfo = hex.EncodeToString(aead.Seal(nonce, nonce, plain, []byte("hichain_exchange_request")))
	out, err = sink.exchange(&in, "ABCDEF")
	if err != nil {
		t.Fatal(err)
	}
	var er exchangeReply
	json.Unmarshal([]byte(out), &er)
	wire, _ := hex.DecodeString(er.Payload.ExAuthInfo)
	opened, err := aead.Open(nil, wire[:12], wire[12:], []byte("hichain_exchange_response"))
	if err != nil {
		t.Fatal(err)
	}
	sjs, sig := opened[:len(opened)-64], opened[len(opened)-64:]
	var id identity
	json.Unmarshal(sjs, &id)
	spk, _ := hex.DecodeString(id.AuthPk)
	if id.AuthID != hex.EncodeToString([]byte("ABCDEF")) || !ed25519.Verify(spk, identityDigest(sinkChallenge, phone.challenge[:], sjs), sig) {
		t.Fatal("sink identity does not verify")
	}

	// Port consultation: IV || CTR(00 00 hi lo) as an ISO-8859-1 string.
	copy(phone.serviceKey[:], svc)
	enc := phone.seal([]byte{0, 0, 0xbe, 0xef})
	runes := make([]rune, len(enc))
	for i, b := range enc {
		runes[i] = rune(b)
	}
	msg, _ := json.Marshal(map[string]string{"port": string(runes)})
	port, err := sink.readPort(string(msg))
	if err != nil || port != 0xbeef {
		t.Fatalf("port %d %v", port, err)
	}

}

func TestWrongPINIsRejected(t *testing.T) {
	sink, _ := newPake()
	var in authIn
	json.Unmarshal([]byte(`{"message":1,"payload":{"operationCode":1,"version":{"minVersion":"1.0.0"}}}`), &in)
	out, _ := sink.start(&in)
	var sr startReply
	json.Unmarshal([]byte(out), &sr)
	salt, _ := hex.DecodeString(sr.Payload.Salt)
	sinkPub, _ := hex.DecodeString(sr.Payload.Epk)
	sinkChallenge, _ := hex.DecodeString(sr.Payload.Challenge)
	wrong := "123456"
	if sink.pin == wrong {
		wrong = "654321"
	}
	phone := &pake{pin: wrong}
	copy(phone.salt[:], salt)
	rand.Read(phone.exponent[:])
	rand.Read(phone.challenge[:])
	phonePub, _ := phone.publicValue()
	shared := padded(new(big.Int).Exp(new(big.Int).SetBytes(sinkPub), new(big.Int).SetBytes(phone.exponent[:]), modp3072))
	key := hkdf32(t, phone, shared, "hichain_speke_sessionkey_info")
	in = authIn{Message: 2}
	in.Payload.Epk = hex.EncodeToString(phonePub)
	in.Payload.Challenge = hex.EncodeToString(phone.challenge[:])
	in.Payload.KcfData = hex.EncodeToString(proof(key, phone.challenge[:], sinkChallenge))
	if _, err := sink.verify(&in); err != errPINMismatch {
		t.Fatalf("want PIN mismatch, got %v", err)
	}
}

func TestRTSPQuirks(t *testing.T) {
	// ANNOUNCE with a blank line after CSeq.
	m, err := parseRTSP([]byte("ANNOUNCE * RTSP/1.0\r\nCSeq: 1\r\n\r\nContent-Type: text/parameters\r\nContent-Length: 55\r\n\r\nencrypt_description: encrypt_list=aes128ctr;version=1\r\n"))
	if err != nil || m.method != "ANNOUNCE" || !strings.Contains(m.fields["encrypt_description"], "aes128ctr") {
		t.Fatalf("announce: %+v %v", m, err)
	}
	// SETUP reply whose Transport line is the "body", no blank line.
	m, err = parseRTSP([]byte("RTSP/1.0 200 OK\r\nCSeq: 3\r\nDate: 2026-12-06 18:20:00 PM Sun\r\nContent-Length: 87\r\nTransport: RTP/AVP/TCP;unicast;server_port=40875;rtcp_port=36491;remotectl_port=43139\r\n"))
	if err != nil || m.status != 200 || m.cseq != 3 {
		t.Fatalf("setup: %+v %v", m, err)
	}
	tr := m.fields["transport"]
	if transportPort(tr, "server_port") != 40875 || transportPort(tr, "rtcp_port") != 36491 || transportPort(tr, "remotectl_port") != 43139 {
		t.Fatalf("transport %q", tr)
	}
	// PLAY reply with an LF-only trailer after the blank line.
	m, err = parseRTSP([]byte("RTSP/1.0 200 OK\r\nCSeq: 4\r\nDate: x\r\n\r\nSession: timeout=30\nRange: npt=now-\n"))
	if err != nil || m.cseq != 4 || m.fields["session"] != "timeout=30" {
		t.Fatalf("play: %+v %v", m, err)
	}
	// GET_PARAMETER asks for names in its body.
	m, _ = parseRTSP([]byte("GET_PARAMETER rtsp://localhost/hisight1.1 RTSP/1.0\r\nCSeq: 3\r\nContent-Type: text/parameters\r\nContent-Length: 30\r\n\r\nhis_version\r\nhis_video_formats\r\nhis_vtp\r\n"))
	r := getParameterReply(m)
	if !strings.Contains(r, "his_version: 1.1\r\n") || !strings.Contains(r, "his_video_formats: "+sinkVideoFormat+"\r\n") || strings.Contains(r, "his_vtp") {
		t.Fatalf("reply %q", r)
	}
	if deviceType("device_type 7;subtype 0;") != 7 {
		t.Fatal("device type")
	}
}

func TestMediaReassembly(t *testing.T) {
	p, _ := newPake()
	rand.Read(p.serviceKey[:])
	es := append([]byte{0, 0, 0, 1, 0x65}, bytes.Repeat([]byte{0xab}, 3000)...) // IDR slice
	wire := p.seal(es)
	const pts = 1992512111
	pes := append([]byte{0, 0, 1, 0xe0, 0, 0, 0x84, 0x80, 5}, ptsBytes(2, pts)...)
	pes = append(pes, wire...)

	a := &assembler{video: true, pake: p}
	seq := uint16(64998)
	var got *unit
	for off := 0; off < len(pes); off += 1000 {
		end := min(off+1000, len(pes))
		pkt := make([]byte, 12, 12+end-off)
		pkt[0], pkt[1] = 0x80, rtpVideo
		if end == len(pes) {
			pkt[1] |= 0x80
		}
		binary.BigEndian.PutUint16(pkt[2:], seq)
		seq++
		if seq == 65000 {
			seq = 0 // HiSight wraps at 65000
		}
		r, err := parseRTP(append(pkt, pes[off:end]...))
		if err != nil {
			t.Fatal(err)
		}
		u, err := a.push(r)
		if err != nil {
			t.Fatal(err)
		}
		if u != nil {
			got = u
		}
	}
	if got == nil || got.pts != pts || !got.key || !bytes.Equal(got.data, es) {
		t.Fatalf("unit %+v", got)
	}
}

func TestTSPackets(t *testing.T) {
	m := newTSMuxer(true)
	psi := m.psi()
	if len(psi) != 2*tsPacket {
		t.Fatalf("psi %d bytes", len(psi))
	}
	// CRC over a section including its CRC is zero.
	secLen := int(binary.BigEndian.Uint16(psi[6:])&0x0fff) + 3
	if crc32mpeg(psi[5:5+secLen]) != 0 {
		t.Fatal("PAT CRC")
	}
	for _, n := range []int{0, 1, 170, 175, 176, 177, 183, 184, 185, 5000} {
		for _, video := range []bool{true, false} {
			out := m.pes(&unit{video: video, pts: 90000, data: bytes.Repeat([]byte{1}, n)})
			if len(out)%tsPacket != 0 {
				t.Fatalf("n=%d video=%v: %d bytes", n, video, len(out))
			}
			total := 0
			for i := 0; i < len(out); i += tsPacket {
				p := out[i : i+tsPacket]
				if p[0] != 0x47 {
					t.Fatalf("sync byte at %d", i)
				}
				start := 4
				if p[3]&0x20 != 0 {
					start += 1 + int(p[4])
				}
				total += tsPacket - start
			}
			if want := n + 14; total != want {
				t.Fatalf("n=%d video=%v: payload %d, want %d", n, video, total, want)
			}
		}
	}
}
