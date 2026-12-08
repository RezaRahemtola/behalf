package chain

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/gnolang/gno/tm2/pkg/amino"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/secp256k1"
	"github.com/gnolang/gno/tm2/pkg/sdk/auth"
	"github.com/gnolang/gno/tm2/pkg/std"
)

// The web app's message builders and key parsing (web/src/lib) are pinned by
// these files; decoding them here proves the chain reads them the same way.
const webTestdata = "../../../web/src/lib/testdata/"

type anyKey struct {
	TypeURL string `json:"type_url"`
	Value   string `json:"value"`
}

// pubKeyFromAny decodes the {type_url, value} form Adena sends as a
// google.protobuf.Any.
func pubKeyFromAny(t *testing.T, a anyKey) crypto.PubKey {
	t.Helper()
	v, err := base64.StdEncoding.DecodeString(a.Value)
	if err != nil {
		t.Fatal(err)
	}
	bz := append([]byte{0x0a, byte(len(a.TypeURL))}, a.TypeURL...)
	bz = append(append(bz, 0x12, byte(len(v))), v...)
	var pub crypto.PubKey
	if err := amino.UnmarshalAny(bz, &pub); err != nil {
		t.Fatalf("any %+v: %v", a, err)
	}
	return pub
}

func TestWebPubKeyFixtures(t *testing.T) {
	bz, err := os.ReadFile(webTestdata + "pubkeys.json")
	if err != nil {
		t.Fatal(err)
	}
	var keys []struct{ Name, Address, Gpub, Pubkey string }
	if err := json.Unmarshal(bz, &keys); err != nil || len(keys) == 0 {
		t.Fatalf("%v %d", err, len(keys))
	}
	for _, k := range keys {
		pub, err := crypto.PubKeyFromBech32(k.Gpub)
		if err != nil {
			t.Fatalf("%s: %v", k.Name, err)
		}
		if pub.Address().String() != k.Address {
			t.Errorf("%s: address %s, fixture %s", k.Name, pub.Address(), k.Address)
		}
		sk, ok := pub.(secp256k1.PubKeySecp256k1)
		if !ok || base64.StdEncoding.EncodeToString(sk[:]) != k.Pubkey {
			t.Errorf("%s: pubkey %x, fixture %s", k.Name, sk, k.Pubkey)
		}
	}
}

func TestWebMsgsGolden(t *testing.T) {
	bz, err := os.ReadFile(webTestdata + "msgs.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(bz, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden) != 5 {
		t.Fatalf("%d golden msgs", len(golden))
	}
	for name, m := range golden {
		var msg std.Msg
		switch m.Type {
		case "/vm.m_call":
			var c vm.MsgCall
			if err := amino.UnmarshalJSON(m.Value, &c); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			msg = c
			if name == "openGrant" && (c.Send.String() != "10000000ugnot" || len(c.Args) != 5 || c.Func != "OpenGrant") {
				t.Errorf("openGrant decoded as %+v", c)
			}
		case "/auth.m_create_session":
			var v struct {
				Creator    string   `json:"creator"`
				SessionKey anyKey   `json:"session_key"`
				ExpiresAt  string   `json:"expires_at"`
				AllowPaths []string `json:"allow_paths"`
				SpendLimit string   `json:"spend_limit"`
			}
			if err := json.Unmarshal(m.Value, &v); err != nil {
				t.Fatal(err)
			}
			creator, err := crypto.AddressFromBech32(v.Creator)
			if err != nil {
				t.Fatal(err)
			}
			exp, err := strconv.ParseInt(v.ExpiresAt, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			limit, err := std.ParseCoins(v.SpendLimit)
			if err != nil {
				t.Fatal(err)
			}
			pub := pubKeyFromAny(t, v.SessionKey)
			if pub.Address().String() != "g12573mg0ckcxnsw6uc8vf8hstj4wzm32kng3ptn" {
				t.Errorf("%s: session key address %s", name, pub.Address())
			}
			msg = auth.MsgCreateSession{Creator: creator, SessionKey: pub, ExpiresAt: exp, AllowPaths: v.AllowPaths, SpendLimit: limit}
		case "/auth.m_revoke_session":
			var v struct {
				Creator    string `json:"creator"`
				SessionKey anyKey `json:"session_key"`
			}
			if err := json.Unmarshal(m.Value, &v); err != nil {
				t.Fatal(err)
			}
			creator, err := crypto.AddressFromBech32(v.Creator)
			if err != nil {
				t.Fatal(err)
			}
			msg = auth.MsgRevokeSession{Creator: creator, SessionKey: pubKeyFromAny(t, v.SessionKey)}
		default:
			t.Fatalf("%s: type %s", name, m.Type)
		}
		if err := msg.ValidateBasic(); err != nil {
			t.Errorf("%s: ValidateBasic: %v", name, err)
		}
		js, err := amino.MarshalJSONAny(msg)
		if err != nil {
			t.Fatal(err)
		}
		var typed struct {
			Type string `json:"@type"`
		}
		if json.Unmarshal(js, &typed); typed.Type != m.Type {
			t.Errorf("%s: amino type %s, golden %s", name, typed.Type, m.Type)
		}
	}
}
