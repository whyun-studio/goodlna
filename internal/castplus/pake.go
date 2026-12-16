package castplus

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
)

// Pairing is HiChain Lite v1 as used by the Cast+ sink: SPEKE over the
// RFC 3526 3072-bit group with the PIN as the password, HMAC key
// confirmation, then an AES-GCM exchange of Ed25519-signed identities. The
// resulting "service key" encrypts the RTSP control channel, RTCP and the
// media payloads with AES-128-CTR.

const (
	pakePublicBytes = 384
	ivSize          = 16 // AES-CTR IV in front of every encrypted frame
	gcmNonceBytes   = 12
	gcmTagBytes     = 16
	sigBytes        = ed25519.SignatureSize
)

// RFC 3526 group 15 (checked as a safe prime in the tests).
var modp3072, _ = new(big.Int).SetString(
	"FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1"+
		"29024E088A67CC74020BBEA63B139B22514A08798E3404DD"+
		"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245"+
		"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED"+
		"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3D"+
		"C2007CB8A163BF0598DA48361C55D39A69163FA8FD24CF5F"+
		"83655D23DCA3AD961C62F356208552BB9ED529077096966D"+
		"670C354E4ABC9804F1746C08CA18217C32905E462E36CE3B"+
		"E39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9"+
		"DE2BCBF6955817183995497CEA956AE515D2261898FA0510"+
		"15728E5A8AAAC42DAD33170D04507A33A85521ABDF1CBA64"+
		"ECFB850458DBEF0A8AEA71575D060C7DB3970F85A6E1E4C7"+
		"ABF5AE8CDB0933D71E8C94E04A25619DCEE3D2261AD2EE6B"+
		"F12FFA06D98A0864D87602733EC86A64521F2B18177B200C"+
		"BBE117577A615D6C770988C0BAD946E208E24FA074E5AB31"+
		"43DB5BFCE0FD108E4B82D120A93AD2CAFFFFFFFFFFFFFFFF", 16)

// pake holds one pairing's secrets.
type pake struct {
	pin           string
	salt          [16]byte
	challenge     [16]byte
	exponent      [32]byte
	peerChallenge [16]byte
	sessionKey    [16]byte // AES-GCM key for the identity exchange
	serviceKey    [16]byte // AES-CTR key for everything after pairing
	verified      bool
}

func newPake() (*pake, error) {
	p := &pake{}
	var digits [6]byte
	for i := 0; i < len(digits); {
		var b [1]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		if b[0] < 250 { // uniform over 0-9
			digits[i] = '0' + b[0]%10
			i++
		}
	}
	p.pin = string(digits[:])
	for _, b := range [][]byte{p.salt[:], p.challenge[:], p.exponent[:]} {
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *pake) derive(secret []byte, info string) ([]byte, error) {
	return hkdf.Key(sha256.New, secret, p.salt[:], info, 32)
}

func padded(x *big.Int) []byte {
	return x.FillBytes(make([]byte, pakePublicBytes))
}

func (p *pake) publicValue() ([]byte, error) {
	secret, err := p.derive([]byte(p.pin), "hichain_speke_base_info")
	if err != nil {
		return nil, err
	}
	base := new(big.Int).SetBytes(secret)
	base.Mul(base, base).Mod(base, modp3072)
	if base.Sign() == 0 || base.Cmp(big.NewInt(1)) == 0 {
		return nil, errors.New("degenerate SPEKE base")
	}
	x := new(big.Int).SetBytes(p.exponent[:])
	if x.Sign() == 0 {
		return nil, errors.New("zero exponent")
	}
	return padded(new(big.Int).Exp(base, x, modp3072)), nil
}

func proof(key, first, second []byte) []byte {
	m := hmac.New(sha256.New, key[16:32])
	m.Write(first)
	m.Write(second)
	return m.Sum(nil)
}

// Auth messages carried in operType 2 (inner "message" codes).
type authVersion struct {
	CurrentVersion string `json:"currentVersion,omitempty"`
	MinVersion     string `json:"minVersion"`
}

type authIn struct {
	Message int `json:"message"`
	Payload struct {
		OperationCode int         `json:"operationCode"`
		Version       authVersion `json:"version"`
		Epk           string      `json:"epk"`
		Challenge     string      `json:"challenge"`
		KcfData       string      `json:"kcfData"`
		ExAuthInfo    string      `json:"exAuthInfo"`
	} `json:"payload"`
}

type startReply struct {
	Message int `json:"message"`
	Payload struct {
		Version   authVersion `json:"version"`
		Challenge string      `json:"challenge"`
		Salt      string      `json:"salt"`
		Epk       string      `json:"epk"`
	} `json:"payload"`
}

type kcfReply struct {
	Message int `json:"message"`
	Payload struct {
		KcfData string `json:"kcfData"`
	} `json:"payload"`
}

type exchangeReply struct {
	Message int `json:"message"`
	Payload struct {
		ExAuthInfo string `json:"exAuthInfo"`
	} `json:"payload"`
}

func marshal(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return string(bytes.TrimRight(buf.Bytes(), "\n"))
}

func readHex(s string, n int) ([]byte, error) {
	if len(s) != 2*n {
		return nil, fmt.Errorf("want %d hex bytes, got %d characters", n, len(s))
	}
	return hex.DecodeString(s)
}

// start answers the phone's first auth message (message 1, operationCode 1)
// with our challenge, salt and SPEKE public value (message 32769).
func (p *pake) start(in *authIn) (string, error) {
	if in.Message != 1 || in.Payload.OperationCode != 1 || in.Payload.Version.MinVersion != "1.0.0" {
		return "", fmt.Errorf("unexpected pairing request (message %d, operation %d, minVersion %q)",
			in.Message, in.Payload.OperationCode, in.Payload.Version.MinVersion)
	}
	pub, err := p.publicValue()
	if err != nil {
		return "", err
	}
	var r startReply
	r.Message = 32769
	r.Payload.Version = authVersion{CurrentVersion: "1.0.0", MinVersion: "1.0.0"}
	r.Payload.Challenge = hex.EncodeToString(p.challenge[:])
	r.Payload.Salt = hex.EncodeToString(p.salt[:])
	r.Payload.Epk = hex.EncodeToString(pub)
	return marshal(r), nil
}

var errPINMismatch = errors.New("PIN proof does not match (wrong PIN?)")

// verify checks the phone's key confirmation (message 2) and returns ours
// (message 32770). On success the session and service keys are set.
func (p *pake) verify(in *authIn) (string, error) {
	if in.Message != 2 {
		return "", fmt.Errorf("expected auth message 2, got %d", in.Message)
	}
	epk, err := readHex(in.Payload.Epk, pakePublicBytes)
	if err != nil {
		return "", fmt.Errorf("epk: %w", err)
	}
	pc, err := readHex(in.Payload.Challenge, 16)
	if err != nil {
		return "", fmt.Errorf("challenge: %w", err)
	}
	kcf, err := readHex(in.Payload.KcfData, 32)
	if err != nil {
		return "", fmt.Errorf("kcfData: %w", err)
	}
	peer := new(big.Int).SetBytes(epk)
	pm1 := new(big.Int).Sub(modp3072, big.NewInt(1))
	if peer.Cmp(big.NewInt(1)) <= 0 || peer.Cmp(pm1) >= 0 {
		return "", errors.New("phone public value out of range")
	}
	// The base is a square, so a valid public value is in the prime-order subgroup.
	q := new(big.Int).Rsh(pm1, 1)
	if new(big.Int).Exp(peer, q, modp3072).Cmp(big.NewInt(1)) != 0 {
		return "", errors.New("phone public value not in the subgroup")
	}
	x := new(big.Int).SetBytes(p.exponent[:])
	shared := padded(new(big.Int).Exp(peer, x, modp3072))
	key, err := p.derive(shared, "hichain_speke_sessionkey_info")
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare(kcf, proof(key, pc, p.challenge[:])) != 1 {
		return "", errPINMismatch
	}
	svc, err := p.derive(key[:16], "hichain_return_key")
	if err != nil {
		return "", err
	}
	copy(p.serviceKey[:], svc)
	copy(p.sessionKey[:], key[:16])
	copy(p.peerChallenge[:], pc)
	p.verified = true
	var r kcfReply
	r.Message = 32770
	r.Payload.KcfData = hex.EncodeToString(proof(key, p.challenge[:], pc))
	return marshal(r), nil
}

type identity struct {
	AuthID string `json:"authId"`
	AuthPk string `json:"authPk"`
}

func identityDigest(first, second, js []byte) []byte {
	h := sha256.New()
	h.Write(first)
	h.Write(second)
	h.Write(js)
	return h.Sum(nil)
}

func (p *pake) gcm() (cipher.AEAD, error) {
	block, err := aes.NewCipher(p.sessionKey[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// exchange verifies the phone's signed identity (message 3) and returns our
// own (message 32771). Allow-once pairing: our key pair is not persisted.
func (p *pake) exchange(in *authIn, udid string) (string, error) {
	if !p.verified {
		return "", errors.New("identity exchange before key confirmation")
	}
	if in.Message != 3 {
		return "", fmt.Errorf("expected auth message 3, got %d", in.Message)
	}
	wire, err := hex.DecodeString(in.Payload.ExAuthInfo)
	if err != nil || len(wire) <= gcmNonceBytes+gcmTagBytes+sigBytes {
		return "", errors.New("invalid exAuthInfo")
	}
	aead, err := p.gcm()
	if err != nil {
		return "", err
	}
	plain, err := aead.Open(nil, wire[:gcmNonceBytes], wire[gcmNonceBytes:], []byte("hichain_exchange_request"))
	if err != nil {
		return "", errors.New("phone identity failed AES-GCM verification")
	}
	js, sig := plain[:len(plain)-sigBytes], plain[len(plain)-sigBytes:]
	var id identity
	if bytes.IndexByte(js, 0) >= 0 || json.Unmarshal(js, &id) != nil || id.AuthID == "" {
		return "", errors.New("invalid phone identity")
	}
	pk, err := readHex(id.AuthPk, ed25519.PublicKeySize)
	if err != nil {
		return "", fmt.Errorf("authPk: %w", err)
	}
	if !ed25519.Verify(pk, identityDigest(p.peerChallenge[:], p.challenge[:], js), sig) {
		return "", errors.New("phone identity signature is invalid")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	ours := []byte(marshal(identity{AuthID: hex.EncodeToString([]byte(udid)), AuthPk: hex.EncodeToString(pub)}))
	ours = append(ours, ed25519.Sign(priv, identityDigest(p.challenge[:], p.peerChallenge[:], ours))...)
	nonce := make([]byte, gcmNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, ours, []byte("hichain_exchange_response"))
	var r exchangeReply
	r.Message = 32771
	r.Payload.ExAuthInfo = hex.EncodeToString(sealed)
	return marshal(r), nil
}

// ctr runs AES-128-CTR with the service key.
func (p *pake) ctr(iv, dst, src []byte) {
	block, _ := aes.NewCipher(p.serviceKey[:])
	cipher.NewCTR(block, iv).XORKeyStream(dst, src)
}

// open decrypts IV || ciphertext.
func (p *pake) open(wire []byte) ([]byte, error) {
	if len(wire) <= ivSize {
		return nil, errors.New("encrypted frame too short")
	}
	out := make([]byte, len(wire)-ivSize)
	p.ctr(wire[:ivSize], out, wire[ivSize:])
	return out, nil
}

// seal encrypts plain as IV || ciphertext with a random IV.
func (p *pake) seal(plain []byte) []byte {
	out := make([]byte, ivSize+len(plain))
	rand.Read(out[:ivSize])
	p.ctr(out[:ivSize], out[ivSize:], plain)
	return out
}

// readPort decodes the operType 3 port consultation: its "port" field is a
// Java ISO-8859-1 string holding IV || AES-CTR(00 00 hi lo).
func (p *pake) readPort(message string) (int, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(message), &fields); err != nil {
		return 0, err
	}
	raw, ok := fields["port"]
	if !ok {
		return 0, errors.New("no port field")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, err
	}
	wire := make([]byte, 0, 20)
	for _, r := range s {
		if r > 0xff {
			return 0, errors.New("port field is not ISO-8859-1")
		}
		wire = append(wire, byte(r))
	}
	if len(wire) != 20 {
		return 0, fmt.Errorf("port field has %d bytes, want 20", len(wire))
	}
	plain, err := p.open(wire)
	if err != nil {
		return 0, err
	}
	if plain[0] != 0 || plain[1] != 0 {
		return 0, errors.New("port field did not decrypt")
	}
	port := int(plain[2])<<8 | int(plain[3])
	if port < 1024 {
		return 0, fmt.Errorf("implausible control port %d", port)
	}
	return port, nil
}
