package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/keys"

	"behalf/bridge/internal/a2a"
	"behalf/bridge/internal/chain"
)

// config is the behalfd serve config file (JSON). Relative paths are
// resolved against the file's directory.
type config struct {
	Listen    string `json:"listen"`    // e.g. "127.0.0.1:8090"
	BaseURL   string `json:"baseURL"`   // public URL; default http://<listen>
	RPC       string `json:"rpc"`       // node RPC
	ChainID   string `json:"chainId"`   // e.g. "dev", "onyx-1"
	IndexerWS string `json:"indexerWS"` // tx-indexer graphql WS; empty polls blocks
	Escrow    string `json:"escrow"`    // r/behalf package path
	Default   string `json:"default"`   // agent at /.well-known/agent-card.json

	Gas struct {
		Fee    string `json:"fee"`
		Wanted int64  `json:"wanted"`
	} `json:"gas"`

	PollInterval     duration `json:"pollInterval"`
	AllowPrivatePush bool     `json:"allowPrivatePush"`
	RateLimit        struct {
		PerSecond float64 `json:"perSecond"`
		Burst     int     `json:"burst"`
	} `json:"rateLimit"`
	MaxOpenTasks int `json:"maxOpenTasks"`

	Signers map[string]signerConfig `json:"signers"`
	Clients []clientConfig          `json:"clients"`
	Agents  []agentConfig           `json:"agents"`

	dir string
}

// signerConfig is a key: a mnemonic file or a gnokey keybase entry. With
// master set it signs as that account's session key.
type signerConfig struct {
	MnemonicFile string `json:"mnemonicFile"`
	Keybase      *struct {
		Home         string `json:"home"`
		Name         string `json:"name"`
		PasswordFile string `json:"passwordFile"`
	} `json:"keybase"`
	Master string `json:"master"`
}

// clientConfig is an external agent allowed to call the bridge. Its bearer
// token is given as a sha256 hex digest, or read from an environment
// variable; the token is never written to the config or logs.
type clientConfig struct {
	Name        string `json:"name"`
	TokenSHA256 string `json:"tokenSHA256"`
	TokenEnv    string `json:"tokenEnv"`
	Signer      string `json:"signer"`
}

type agentConfig struct {
	Name  string `json:"name"`
	Realm string `json:"realm"`
	Kind  string `json:"kind"` // realm | approvals
	Paid  bool   `json:"paid"`
	TCK   bool   `json:"tck"`
}

type duration time.Duration

func (d *duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	*d = duration(v)
	return err
}

func loadConfig(path string) (*config, error) {
	bz, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &config{dir: filepath.Dir(path)}
	dec := json.NewDecoder(strings.NewReader(string(bz)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Listen == "" || c.RPC == "" || c.ChainID == "" || len(c.Agents) == 0 || len(c.Clients) == 0 {
		return nil, fmt.Errorf("%s: listen, rpc, chainId, clients and agents are required", path)
	}
	switch {
	case c.RateLimit.PerSecond == 0:
		c.RateLimit.PerSecond, c.RateLimit.Burst = 5, 20
	case c.RateLimit.PerSecond < 0 || c.RateLimit.Burst < 0:
		return nil, fmt.Errorf("%s: rateLimit must not be negative", path)
	case c.RateLimit.Burst == 0:
		c.RateLimit.Burst = int(math.Max(1, math.Ceil(c.RateLimit.PerSecond)))
	}
	if c.BaseURL == "" {
		c.BaseURL = "http://" + c.Listen
	}
	return c, nil
}

func (c *config) path(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.dir, p)
}

func (c *config) signer(name string) (chain.Signer, error) {
	sc, ok := c.Signers[name]
	if !ok {
		return chain.Signer{}, fmt.Errorf("signer %q not configured", name)
	}
	var s chain.Signer
	var err error
	switch {
	case sc.MnemonicFile != "":
		var bz []byte
		if bz, err = os.ReadFile(c.path(sc.MnemonicFile)); err != nil {
			return chain.Signer{}, err
		}
		s, err = chain.MnemonicSigner(strings.TrimSpace(string(bz)))
	case sc.Keybase != nil:
		var kb keys.Keybase
		if kb, err = keys.NewKeyBaseFromDir(c.path(sc.Keybase.Home)); err != nil {
			return chain.Signer{}, err
		}
		pass := ""
		if sc.Keybase.PasswordFile != "" {
			bz, err := os.ReadFile(c.path(sc.Keybase.PasswordFile))
			if err != nil {
				return chain.Signer{}, err
			}
			pass = strings.TrimSpace(string(bz))
		}
		s, err = chain.KeybaseSigner(kb, sc.Keybase.Name, pass)
	default:
		return chain.Signer{}, fmt.Errorf("signer %q: set mnemonicFile or keybase", name)
	}
	if err != nil {
		return chain.Signer{}, err
	}
	if sc.Master != "" {
		master, err := crypto.AddressFromBech32(sc.Master)
		if err != nil {
			return chain.Signer{}, fmt.Errorf("signer %q master: %w", name, err)
		}
		s = s.AsSession(master)
	}
	return s, nil
}

func (c *config) serverConfig() (a2a.Config, error) {
	out := a2a.Config{
		BaseURL: c.BaseURL, ChainID: c.ChainID, Escrow: c.Escrow, Default: c.Default,
		PollInterval: time.Duration(c.PollInterval), AllowPrivatePush: c.AllowPrivatePush,
		RateLimit:    a2a.RateLimit{PerSecond: c.RateLimit.PerSecond, Burst: c.RateLimit.Burst},
		MaxOpenTasks: c.MaxOpenTasks,
	}
	for _, cc := range c.Clients {
		s, err := c.signer(cc.Signer)
		if err != nil {
			return a2a.Config{}, fmt.Errorf("client %s: %w", cc.Name, err)
		}
		h, err := tokenHash(cc)
		if err != nil {
			return a2a.Config{}, fmt.Errorf("client %s: %w", cc.Name, err)
		}
		out.Clients = append(out.Clients, a2a.ClientConfig{Name: cc.Name, TokenHash: h, Signer: s})
	}
	for _, ac := range c.Agents {
		out.Agents = append(out.Agents, a2a.AgentConfig{Name: ac.Name, Realm: ac.Realm, Kind: ac.Kind, Paid: ac.Paid, TCK: ac.TCK})
	}
	return out, nil
}

func tokenHash(cc clientConfig) ([32]byte, error) {
	var h [32]byte
	switch {
	case cc.TokenSHA256 != "" && cc.TokenEnv == "":
		bz, err := hex.DecodeString(cc.TokenSHA256)
		if err != nil || len(bz) != 32 {
			return h, fmt.Errorf("tokenSHA256 must be 64 hex digits")
		}
		copy(h[:], bz)
	case cc.TokenEnv != "" && cc.TokenSHA256 == "":
		tok := os.Getenv(cc.TokenEnv)
		if len(tok) < 16 {
			return h, fmt.Errorf("$%s must hold a token of at least 16 characters", cc.TokenEnv)
		}
		h = sha256.Sum256([]byte(tok))
	default:
		return h, fmt.Errorf("set exactly one of tokenSHA256 and tokenEnv")
	}
	return h, nil
}
