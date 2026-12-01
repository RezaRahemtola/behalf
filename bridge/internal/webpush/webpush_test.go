package webpush

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mustDecode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := Decode(strings.Join(strings.Fields(s), ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 8291 Appendix A / section 5.
func TestEncryptRFC8291Vector(t *testing.T) {
	as, err := ecdh.P256().NewPrivateKey(mustDecode(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	k := Keys{
		P256dh: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
		Auth:   "BTBZMqHH6r4Tts7J_aSIgg",
	}
	got, err := encrypt(k, []byte("When I grow up, I want to be a watermelon"), mustDecode(t, "DGv6ra1nlYgDCS1FRnbzlw"), as)
	if err != nil {
		t.Fatal(err)
	}
	want := `DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml
		mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT
		pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN`
	if b64.EncodeToString(got) != strings.Join(strings.Fields(want), "") {
		t.Fatalf("ciphertext\n got %s\nwant %s", b64.EncodeToString(got), want)
	}
	ua, _ := ecdh.P256().NewPrivateKey(mustDecode(t, "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"))
	plain, err := Decrypt(ua, mustDecode(t, k.Auth), got)
	if err != nil || string(plain) != "When I grow up, I want to be a watermelon" {
		t.Fatalf("decrypt %q, %v", plain, err)
	}
}

func TestKeysCheck(t *testing.T) {
	for _, k := range []Keys{
		{P256dh: "", Auth: "BTBZMqHH6r4Tts7J_aSIgg"},
		{P256dh: "AAAA", Auth: "BTBZMqHH6r4Tts7J_aSIgg"},
		{P256dh: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", Auth: "AAAA"},
	} {
		if k.Check() == nil {
			t.Errorf("%+v accepted", k)
		}
	}
}

func TestVAPIDParse(t *testing.T) {
	pub, priv, err := GenerateVAPID()
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParseVAPID(pub, priv)
	if err != nil || v.PublicKey() != pub {
		t.Fatalf("%v %v", v, err)
	}
	other, _, _ := GenerateVAPID()
	if _, err := ParseVAPID(other, priv); err == nil {
		t.Fatal("mismatched public key accepted")
	}
	if _, err := ParseVAPID(pub, "AAAA"); err == nil {
		t.Fatal("short private key accepted")
	}
}

// verifyVAPID checks an Authorization header the way a push service does.
func verifyVAPID(t *testing.T, h, aud string) map[string]any {
	t.Helper()
	tok, k, ok := strings.Cut(strings.TrimPrefix(h, "vapid t="), ", k=")
	if !ok || !strings.HasPrefix(h, "vapid t=") {
		t.Fatalf("header %q", h)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt %q", tok)
	}
	pub := mustDecode(t, k)
	x, y := elliptic.Unmarshal(elliptic.P256(), pub)
	sig := mustDecode(t, parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(&ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, sum[:],
		new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("bad VAPID signature")
	}
	var claims map[string]any
	json.Unmarshal(mustDecode(t, parts[1]), &claims)
	if claims["aud"] != aud {
		t.Fatalf("aud %v, want %s", claims["aud"], aud)
	}
	return claims
}

func TestSend(t *testing.T) {
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	pub, priv, _ := GenerateVAPID()
	v, _ := ParseVAPID(pub, priv)
	status := http.StatusCreated
	var got []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := verifyVAPID(t, r.Header.Get("Authorization"), "http://"+r.Host)
		if claims["sub"] != "mailto:ops@example.org" || r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") == "" {
			t.Errorf("claims %v headers %v", claims, r.Header)
		}
		body, _ := io.ReadAll(r.Body)
		got, _ = Decrypt(ua, auth, body)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	s := &Sender{VAPID: v, Subject: "mailto:ops@example.org"}
	sub := Subscription{Endpoint: srv.URL + "/push/abc", Keys: Keys{P256dh: b64.EncodeToString(ua.PublicKey().Bytes()), Auth: b64.EncodeToString(auth)}}
	if err := s.Send(context.Background(), sub, []byte(`{"title":"x"}`)); err != nil || string(got) != `{"title":"x"}` {
		t.Fatalf("send %q, %v", got, err)
	}
	for _, code := range []int{http.StatusOK, http.StatusAccepted} {
		status = code
		if err := s.Send(context.Background(), sub, []byte("x")); err != nil {
			t.Fatalf("%d: %v", code, err)
		}
	}
	status = http.StatusGone
	var se *StatusError
	if err := s.Send(context.Background(), sub, []byte("x")); !errors.As(err, &se) || !se.Gone() {
		t.Fatalf("gone: %v", err)
	}
}
