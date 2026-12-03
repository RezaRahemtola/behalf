package ap2

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/attestation-v1.json")

// golden is a cross-language vector: other verifier implementations must
// produce the same message and signature from the same seed and payment.
type golden struct {
	Seed        string  `json:"seed"`
	PublicKey   string  `json:"publicKey"`
	Payment     Payment `json:"payment"`
	Message     string  `json:"message"`
	Attestation string  `json:"attestation"`
}

func goldenInput() (ed25519.PrivateKey, Payment) {
	seed := sha256.Sum256([]byte("behalf ap2 golden verifier"))
	open := sha256.Sum256([]byte("open mandate"))
	closed := sha256.Sum256([]byte("closed mandate"))
	return ed25519.NewKeyFromSeed(seed[:]), Payment{
		ChainID:   "dev",
		Realm:     "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0",
		GrantID:   1,
		Mandate:   hex.EncodeToString(open[:]),
		Closed:    hex.EncodeToString(closed[:]),
		Payee:     "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0",
		Amount:    100000,
		PaymentID: "task-1",
		Deadline:  1800000000,
		Ref:       "in:3f2a",
	}
}

func TestGolden(t *testing.T) {
	key, p := goldenInput()
	msg, err := p.Message()
	if err != nil {
		t.Fatal(err)
	}
	att, err := Attest(key, p)
	if err != nil {
		t.Fatal(err)
	}
	got := golden{hex.EncodeToString(key.Seed()), PublicKeyHex(key), p, string(msg), att}
	const path = "testdata/attestation-v1.json"
	if *update {
		bz, _ := json.MarshalIndent(got, "", "  ")
		if err := os.WriteFile(path, append(bz, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bz, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want golden
	if err := json.Unmarshal(bz, &want); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("golden mismatch:\n got %+v\nwant %+v", got, want)
	}
	if !Verify(key.Public().(ed25519.PublicKey), p, att) {
		t.Fatal("golden attestation does not verify")
	}
}

func TestVerifyRejectsChanges(t *testing.T) {
	key, p := goldenInput()
	att, err := Attest(key, p)
	if err != nil {
		t.Fatal(err)
	}
	pub := key.Public().(ed25519.PublicKey)
	for name, mut := range map[string]func(*Payment){
		"chain":    func(q *Payment) { q.ChainID = "onyx-1" },
		"realm":    func(q *Payment) { q.Realm += "x" },
		"grant":    func(q *Payment) { q.GrantID++ },
		"mandate":  func(q *Payment) { q.Mandate = q.Closed },
		"closed":   func(q *Payment) { q.Closed = q.Mandate },
		"payee":    func(q *Payment) { q.Payee = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5" },
		"amount":   func(q *Payment) { q.Amount++ },
		"payment":  func(q *Payment) { q.PaymentID = "task-2" },
		"deadline": func(q *Payment) { q.Deadline++ },
		"ref":      func(q *Payment) { q.Ref = "" },
	} {
		q := p
		mut(&q)
		if Verify(pub, q, att) {
			t.Errorf("%s: changed payment still verifies", name)
		}
	}
	other := ed25519.NewKeyFromSeed(make([]byte, 32))
	if Verify(other.Public().(ed25519.PublicKey), p, att) {
		t.Error("other key verifies")
	}
	if Verify(pub, p, att[:126]) {
		t.Error("short attestation verifies")
	}
	p.Ref = "a\nb"
	if _, err := Attest(key, p); err == nil {
		t.Error("newline accepted")
	}
}
