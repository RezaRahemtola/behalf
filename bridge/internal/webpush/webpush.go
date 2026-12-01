// Package webpush sends Web Push messages: payloads encrypted with
// aes128gcm (RFC 8291) and signed with a VAPID key (RFC 8292).
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

var b64 = base64.RawURLEncoding

// Decode reads base64url with or without padding.
func Decode(s string) ([]byte, error) {
	for len(s) > 0 && s[len(s)-1] == '=' {
		s = s[:len(s)-1]
	}
	return b64.DecodeString(s)
}

// Keys are a subscription's public key (p256dh, uncompressed P-256 point)
// and auth secret, base64url as PushSubscription.toJSON() gives them.
type Keys struct {
	P256dh string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// Subscription is a browser push subscription.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     Keys   `json:"keys"`
}

// Check validates the key material (not the endpoint).
func (k Keys) Check() error {
	pub, err := Decode(k.P256dh)
	if err != nil {
		return fmt.Errorf("p256dh: %w", err)
	}
	if _, err := ecdh.P256().NewPublicKey(pub); err != nil {
		return fmt.Errorf("p256dh: %w", err)
	}
	auth, err := Decode(k.Auth)
	if err != nil || len(auth) != 16 {
		return errors.New("auth: want 16 bytes base64url")
	}
	return nil
}

// recordSize is the aes128gcm record size; payloads fit one record.
const recordSize = 4096

// MaxPayload is the largest plaintext one record carries.
const MaxPayload = recordSize - 16 - 1 - 86

// Encrypt encrypts payload for the subscription keys as one aes128gcm
// record.
func Encrypt(k Keys, payload []byte) ([]byte, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	as, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return encrypt(k, payload, salt, as)
}

func encrypt(k Keys, payload, salt []byte, as *ecdh.PrivateKey) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, fmt.Errorf("payload %d bytes > %d", len(payload), MaxPayload)
	}
	if err := k.Check(); err != nil {
		return nil, err
	}
	uaRaw, _ := Decode(k.P256dh)
	auth, _ := Decode(k.Auth)
	ua, _ := ecdh.P256().NewPublicKey(uaRaw)
	secret, err := as.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPub := as.PublicKey().Bytes()
	keyInfo := append(append([]byte("WebPush: info\x00"), uaRaw...), asPub...)
	ikm, err := hkdf.Key(sha256.New, secret, auth, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Write(salt)
	binary.Write(&out, binary.BigEndian, uint32(recordSize))
	out.WriteByte(byte(len(asPub)))
	out.Write(asPub)
	plain := append(append([]byte{}, payload...), 0x02)
	out.Write(gcm.Seal(nil, nonce, plain, nil))
	return out.Bytes(), nil
}

// VAPID is the application server's signing key.
type VAPID struct {
	key *ecdsa.PrivateKey
	pub string // base64url uncompressed point
}

// GenerateVAPID makes a key pair, base64url encoded (public: uncompressed
// point, private: 32-byte scalar).
func GenerateVAPID() (public, private string, err error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return b64.EncodeToString(k.PublicKey().Bytes()), b64.EncodeToString(k.Bytes()), nil
}

// ParseVAPID loads a key pair made by GenerateVAPID; the public key must
// match the private one.
func ParseVAPID(public, private string) (*VAPID, error) {
	d, err := Decode(private)
	if err != nil || len(d) != 32 {
		return nil, errors.New("vapid private key: want 32 bytes base64url")
	}
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	if err != nil {
		return nil, fmt.Errorf("vapid private key: %w", err)
	}
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	if p, err := Decode(public); err != nil || !bytes.Equal(p, pub) {
		return nil, errors.New("vapid public key does not match the private key")
	}
	return &VAPID{key: k, pub: b64.EncodeToString(pub)}, nil
}

// PublicKey is the applicationServerKey browsers subscribe with.
func (v *VAPID) PublicKey() string { return v.pub }

// Authorization is the "vapid t=…, k=…" header for a push to endpoint,
// valid until exp (at most 24 h ahead per RFC 8292).
func (v *VAPID) Authorization(endpoint, subject string, exp time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	hdr := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, _ := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": exp.Unix(), "sub": subject})
	signing := hdr + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, v.key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signing + "." + b64.EncodeToString(sig) + ", k=" + v.pub, nil
}

// Sender posts encrypted messages to push services.
type Sender struct {
	VAPID   *VAPID
	Subject string // mailto: or https: contact for push services
	TTL     time.Duration
	Client  *http.Client
	Now     func() time.Time
}

// StatusError is a push service's refusal.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string {
	return "push service: HTTP " + strconv.Itoa(e.Code) + ": " + e.Body
}

// Gone reports a subscription the push service no longer knows.
func (e *StatusError) Gone() bool { return e.Code == http.StatusNotFound || e.Code == http.StatusGone }

// Temporary reports a refusal worth retrying.
func (e *StatusError) Temporary() bool { return e.Code == http.StatusTooManyRequests || e.Code >= 500 }

// Send encrypts payload for sub and posts it.
func (s *Sender) Send(ctx context.Context, sub Subscription, payload []byte) error {
	body, err := Encrypt(sub.Keys, payload)
	if err != nil {
		return err
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	auth, err := s.VAPID.Authorization(sub.Endpoint, s.Subject, now().Add(12*time.Hour))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	ttl := s.TTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(ttl.Seconds())))
	req.Header.Set("Urgency", "high")
	c := s.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// RFC 8030: 201 Created, or 202 Accepted with a push receipt.
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusAccepted {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return &StatusError{Code: resp.StatusCode, Body: string(msg)}
}

// Decrypt is the browser side of Encrypt: it opens a one-record aes128gcm
// body with the subscription's private key and auth secret.
func Decrypt(ua *ecdh.PrivateKey, auth, body []byte) ([]byte, error) {
	if len(body) < 21 || int(body[20]) != 65 || len(body) < 21+65+17 {
		return nil, errors.New("aes128gcm: short or malformed header")
	}
	salt, asPub, ct := body[:16], body[21:86], body[86:]
	as, err := ecdh.P256().NewPublicKey(asPub)
	if err != nil {
		return nil, err
	}
	secret, err := ua.ECDH(as)
	if err != nil {
		return nil, err
	}
	keyInfo := append(append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...), asPub...)
	ikm, err := hkdf.Key(sha256.New, secret, auth, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, err
	}
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		return nil, errors.New("aes128gcm: missing last-record delimiter")
	}
	return plain[:len(plain)-1], nil
}
