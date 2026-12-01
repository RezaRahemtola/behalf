package chain

import (
	"fmt"

	"github.com/gnolang/gno/gno.land/pkg/gnoclient"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/keys"
)

// Signer is a key that signs txs, either for its own account or as a session
// key of a master account.
type Signer struct {
	kb     keys.Keybase
	name   string
	pass   string
	master crypto.Address
	key    crypto.Address
}

// KeybaseSigner signs with key name (or bech32 address) from kb.
func KeybaseSigner(kb keys.Keybase, name, pass string) (Signer, error) {
	info, err := kb.GetByNameOrAddress(name)
	if err != nil {
		return Signer{}, fmt.Errorf("signer %q: %w", name, err)
	}
	return Signer{kb: kb, name: name, pass: pass, key: info.GetAddress()}, nil
}

// MnemonicSigner signs with the secp256k1 key derived from mnemonic at
// account 0, index 0 (gnokey's default path).
func MnemonicSigner(mnemonic string) (Signer, error) {
	kb := keys.NewInMemory()
	if _, err := kb.CreateAccount("key", mnemonic, "", "", 0, 0); err != nil {
		return Signer{}, fmt.Errorf("mnemonic signer: %w", err)
	}
	return KeybaseSigner(kb, "key", "")
}

// AsSession returns s signing as a session key of master: txs carry
// MsgCall.caller = master and use the session account's number/sequence.
func (s Signer) AsSession(master crypto.Address) Signer {
	s.master = master
	return s
}

// Key is the address of the signing key itself.
func (s Signer) Key() crypto.Address { return s.key }

// Caller is the address the chain sees as the tx caller: the master for a
// session signer, the key's own address otherwise.
func (s Signer) Caller() crypto.Address {
	if s.IsSession() {
		return s.master
	}
	return s.key
}

// IsSession reports whether s signs as a session key.
func (s Signer) IsSession() bool { return !s.master.IsZero() }

// PubKey returns the signing key's public key.
func (s Signer) PubKey() (crypto.PubKey, error) {
	info, err := s.kb.GetByNameOrAddress(s.name)
	if err != nil {
		return nil, err
	}
	return info.GetPubKey(), nil
}

func (s Signer) gno(chainID string) gnoclient.Signer {
	return gnoclient.SignerFromKeybase{
		Keybase:  s.kb,
		Account:  s.name,
		Password: s.pass,
		ChainID:  chainID,
		Master:   s.master,
	}
}
