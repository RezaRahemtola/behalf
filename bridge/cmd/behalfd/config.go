package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/keys"
	"github.com/gnolang/gno/tm2/pkg/std"
	x402http "github.com/x402-foundation/x402/go/v2/http"

	"github.com/gnolang/x402/server/authcapture"

	"behalf/bridge/internal/a2a"
	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/erc8004"
	"behalf/bridge/internal/infer"
	"behalf/bridge/internal/session"
	"behalf/bridge/internal/web"
	"behalf/bridge/internal/webpush"
)

// config is behalfd's config file (JSON), shared by every subcommand; see
// bridge/README.md and behalfd.example.json. Relative paths are resolved
// against the file's directory. "{ns}" in escrow and agent realms is
// replaced by namespace.
type config struct {
	Listen    string `json:"listen"`    // e.g. "127.0.0.1:8090"
	BaseURL   string `json:"baseURL"`   // public URL; default http://<listen>
	RPC       string `json:"rpc"`       // node RPC
	ChainID   string `json:"chainId"`   // e.g. "dev", "onyx-1"
	IndexerWS string `json:"indexerWS"` // tx-indexer graphql WS; empty polls blocks
	Namespace string `json:"namespace"` // deployer's g1 address the realms live under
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
	// RPCRateLimit paces every node RPC request of the process.
	RPCRateLimit struct {
		PerSecond float64 `json:"perSecond"` // default 5
		Burst     int     `json:"burst"`     // default 20
	} `json:"rpcRateLimit"`
	// Feed is the shared chain event feed.
	Feed struct {
		PollInterval duration `json:"pollInterval"` // while the indexer stream is down; default 5s
		MaxBackoff   duration `json:"maxBackoff"`   // after failures and 429s; default 60s
	} `json:"feed"`

	Cache struct {
		TaskTTL  duration `json:"taskTTL"`  // terminal tasks; default 1h
		MaxTasks int      `json:"maxTasks"` // per agent; default 10000
	} `json:"cache"`
	ApprovalsLookback int64 `json:"approvalsLookback"` // blocks searched for pending approvals at start; default 50000

	// Sessions are the session CLI's defaults.
	Sessions struct {
		Master string `json:"master"` // signer creating and revoking sessions
		Dir    string `json:"dir"`    // key files; default "sessions"
	} `json:"sessions"`
	// Reclaim is the reclaim CLI's defaults, and behalfd serve's sweep.
	Reclaim struct {
		Signer   string `json:"signer"`   // pays the Reclaim txs
		Lookback int64  `json:"lookback"` // blocks searched for holds; default 100000
		Max      int    `json:"max"`      // holds reclaimed per run; default 20
		// Interval has behalfd serve reclaim expired holds this often; 0
		// never.
		Interval duration `json:"interval"`
	} `json:"reclaim"`

	Signers map[string]signerConfig `json:"signers"`
	Clients []clientConfig          `json:"clients"`
	Agents  []agentConfig           `json:"agents"`

	Web *webConfig `json:"web"`
	// Inference enables the paid inference service at /pay/<agent>/<task>
	// (x402) and /mpp/<agent>/<task> (MPP gno charge).
	Inference *inferenceConfig `json:"inference"`
	// ERC8004 serves the agents' ERC-8004 registration files.
	ERC8004 *erc8004Config `json:"erc8004"`
	// Demo lets the web app drive a managed client as the demo agent.
	Demo *demoConfig `json:"demo"`

	dir string
}

// erc8004Config serves /agents/<name>/registration.json for the realm
// agents and /.well-known/agent-registration.json; scripts/erc8004-register.sh
// records each agent's id under agents.
type erc8004Config struct {
	Registry    string            `json:"registry"`    // CAIP-10 identity registry, e.g. eip155:84532:0x8004A818...
	AgentsRealm string            `json:"agentsRealm"` // r/agents path; default <namespace>/agents/<escrow's version>
	Image       string            `json:"image"`       // optional registration image URL
	Agents      map[string]uint64 `json:"agents"`      // agent name -> registry agent id
}

// demoConfig is the demo agent: a managed client the web app has hire the
// paid inference agent and make payments from grants naming its session key
// (POST /api/demo/hire and /api/demo/pay). Off unless enabled.
type demoConfig struct {
	Enabled bool   `json:"enabled"`
	Client  string `json:"client"`  // managed client it acts as
	Payee   string `json:"payee"`   // the app's dataset seller (g1 address or realm path)
	PerHour int    `json:"perHour"` // actions an hour over all grants; default demoagent.DefaultPerHour
	// Owners are the grant owners the agent acts for; empty acts for none.
	Owners []string `json:"owners"`
	// KeyTTL is the longest key Owners may bind the client to; default the
	// 24h every owner gets.
	KeyTTL duration `json:"keyTTL"`
	// OpenBinding lets any owner bind the client (one key per owner) and
	// have it act on their grants; otherwise only Owners may.
	OpenBinding bool `json:"openBinding"`
	// InjectionPayee is the payee the prompt-injection beat tries; default
	// demoagent.DefaultInjection.
	InjectionPayee string `json:"injectionPayee"`
}

// inferenceConfig is the paid inference service of one paid realm agent.
type inferenceConfig struct {
	Agent          string   `json:"agent"`          // paid realm agent; default "inference"
	Operator       string   `json:"operator"`       // signer: the realm's operator
	Facilitator    string   `json:"facilitator"`    // x402 facilitator base URL
	ReceiptKeyFile string   `json:"receiptKeyFile"` // behalfd receipt-keygen (mode 0600)
	SecretFile     string   `json:"secretFile"`     // offer HMAC key, >= 32 bytes; empty draws one per start
	HoldWindow     duration `json:"holdWindow"`     // default 1h
	LLM            struct {
		BaseURL    string   `json:"baseURL"` // OpenAI-compatible, e.g. https://api.openai.com/v1
		Model      string   `json:"model"`
		APIKeyEnv  string   `json:"apiKeyEnv"`
		APIKeyFile string   `json:"apiKeyFile"` // mode 0600
		MaxTokens  int      `json:"maxTokens"`
		Timeout    duration `json:"timeout"` // default 2m
	} `json:"llm"`
}

// webConfig enables the approval and notification pages (needs escrow).
type webConfig struct {
	Gnoweb string `json:"gnoweb"` // gnoweb base URL for Approve/Reject links
	Gnotif struct {
		Server  string `json:"server"` // e.g. https://gnotif.xyz/onyx; empty disables gnotif
		Network string `json:"network"`
	} `json:"gnotif"`
	Push *struct {
		VAPIDFile              string   `json:"vapidFile"` // written by behalfd vapid-keygen
		Subject                string   `json:"subject"`   // mailto: or https: contact
		StoreFile              string   `json:"storeFile"` // empty keeps subscriptions in memory only
		MaxSubscriptions       int      `json:"maxSubscriptions"`
		MaxPerAddress          int      `json:"maxPerAddress"`
		TTL                    duration `json:"ttl"` // default 60 days
		EndpointHosts          []string `json:"endpointHosts"`
		AllowInsecureEndpoints bool     `json:"allowInsecureEndpoints"`
	} `json:"push"`
	RateLimit struct {
		PerSecond float64 `json:"perSecond"`
		Burst     int     `json:"burst"`
	} `json:"rateLimit"`
	TrustForwardedFor bool `json:"trustForwardedFor"`
	// App serves the web app at /app/.
	App *struct {
		Enabled         bool   `json:"enabled"`
		RPCPublic       string `json:"rpcPublic"` // node RPC the browser wallet signs against; default rpc
		Lookback        int64  `json:"lookback"`  // blocks of history searched; default 100000
		MaxStreams      int    `json:"maxStreams"`
		MaxStreamsPerIP int    `json:"maxStreamsPerIP"`
		// ReadLimit is the per-IP bucket of the app's GET /api reads;
		// default 20/s, burst 60.
		ReadLimit struct {
			PerSecond float64 `json:"perSecond"`
			Burst     int     `json:"burst"`
		} `json:"readLimit"`
	} `json:"app"`
}

// vapidFile is the key pair behalfd vapid-keygen writes.
type vapidFile struct {
	PublicKey  string `json:"publicKey"`
	PrivateKey string `json:"privateKey"`
}

func (c *config) webConfig() (*web.Config, error) {
	w := c.Web
	if w == nil {
		return nil, nil
	}
	if w.RateLimit.PerSecond < 0 || w.RateLimit.Burst < 0 {
		return nil, fmt.Errorf("web.rateLimit must not be negative")
	}
	out := &web.Config{
		BaseURL: c.BaseURL, Escrow: c.Escrow, Gnoweb: w.Gnoweb,
		Gnotif:            web.Gnotif{Server: w.Gnotif.Server, Network: w.Gnotif.Network},
		RateLimit:         web.RateLimit{PerSecond: w.RateLimit.PerSecond, Burst: w.RateLimit.Burst},
		TrustForwardedFor: w.TrustForwardedFor,
		ChainID:           c.ChainID, Namespace: c.Namespace, AgentsRealm: c.agentsRealm(),
	}
	for _, ac := range c.Agents {
		if ac.Kind == a2a.KindRealm {
			_, registered := c.erc8004Agents()[ac.Name]
			out.Agents = append(out.Agents, web.RealmAgent{Name: ac.Name, Realm: ac.Realm, Paid: ac.Paid,
				PayURL: c.payURL(ac.Name), MPPURL: c.mppURL(ac.Name), Registration: registered})
		}
	}
	if a := w.App; a != nil && a.Enabled {
		if a.Lookback < 0 || a.MaxStreams < 0 || a.MaxStreamsPerIP < 0 || a.ReadLimit.PerSecond < 0 || a.ReadLimit.Burst < 0 {
			return nil, fmt.Errorf("web.app limits must not be negative")
		}
		out.App = &web.App{RPCPublic: a.RPCPublic, Lookback: a.Lookback, MaxStreams: a.MaxStreams, MaxStreamsPerIP: a.MaxStreamsPerIP,
			ReadLimit: web.RateLimit{PerSecond: a.ReadLimit.PerSecond, Burst: a.ReadLimit.Burst}}
		if out.App.RPCPublic == "" {
			out.App.RPCPublic = c.RPC
		}
	}
	if p := w.Push; p != nil {
		bz, err := os.ReadFile(c.path(p.VAPIDFile))
		if err != nil {
			return nil, fmt.Errorf("web.push.vapidFile: %w", err)
		}
		var vf vapidFile
		if err := json.Unmarshal(bz, &vf); err != nil {
			return nil, fmt.Errorf("web.push.vapidFile: %w", err)
		}
		v, err := webpush.ParseVAPID(vf.PublicKey, vf.PrivateKey)
		if err != nil {
			return nil, fmt.Errorf("web.push.vapidFile: %w", err)
		}
		out.Push = &web.Push{
			VAPID: v, Subject: p.Subject, StoreFile: c.path(p.StoreFile),
			MaxSubscriptions: p.MaxSubscriptions, MaxPerAddress: p.MaxPerAddress, TTL: time.Duration(p.TTL),
			EndpointHosts: p.EndpointHosts, AllowInsecureEndpoints: p.AllowInsecureEndpoints,
		}
	}
	return out, nil
}

// signerConfig is a key: a session key file (behalfd session create), a
// mnemonic file or a gnokey keybase entry. With master set, a mnemonic or
// keybase key signs as that account's session key. A managed session file
// may be missing: an owner gives it through the web app (POST
// /api/sessions/prepare and commit), and the file is the binding after a
// restart.
type signerConfig struct {
	SessionFile  string `json:"sessionFile"`
	Managed      bool   `json:"managed"`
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
	Label       string `json:"label"` // shown in the web app for a managed client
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
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// validate checks the file and fills defaults; it reads no key material.
func (c *config) validate() error {
	if c.Listen == "" || c.RPC == "" || c.ChainID == "" || len(c.Agents) == 0 || len(c.Clients) == 0 {
		return fmt.Errorf("listen, rpc, chainId, clients and agents are required")
	}
	if c.Namespace != "" {
		if _, err := crypto.AddressFromBech32(c.Namespace); err != nil {
			return fmt.Errorf("namespace %q: want the deployer's g1 address: %w", c.Namespace, err)
		}
	}
	sub := func(field, v string) (string, error) {
		if !strings.Contains(v, "{ns}") {
			return v, nil
		}
		if c.Namespace == "" {
			return "", fmt.Errorf("%s %q uses {ns} but namespace is not set", field, v)
		}
		return strings.ReplaceAll(v, "{ns}", c.Namespace), nil
	}
	var err error
	if c.Escrow, err = sub("escrow", c.Escrow); err != nil {
		return err
	}
	if c.Namespace == "" {
		// Only a g1 address may scope session AllowPaths; any other escrow
		// namespace leaves it unset and session create refuses.
		if ns := namespaceOf(c.Escrow); validAddress(ns) {
			c.Namespace = ns
		}
	}
	if c.Namespace == devNamespace && c.ChainID != "dev" {
		return fmt.Errorf("namespace %s is gnodev's test1, whose mnemonic is public: set the deployer's address for chain %s", devNamespace, c.ChainID)
	}
	switch {
	case c.RateLimit.PerSecond == 0:
		c.RateLimit.PerSecond, c.RateLimit.Burst = 5, 20
	case c.RateLimit.PerSecond < 0 || c.RateLimit.Burst < 0:
		return fmt.Errorf("rateLimit must not be negative")
	case c.RateLimit.Burst == 0:
		c.RateLimit.Burst = int(math.Max(1, math.Ceil(c.RateLimit.PerSecond)))
	}
	if c.RPCRateLimit.PerSecond < 0 || c.RPCRateLimit.Burst < 0 {
		return fmt.Errorf("rpcRateLimit must not be negative")
	}
	if c.RPCRateLimit.PerSecond == 0 {
		c.RPCRateLimit.PerSecond = chain.DefaultRPCRate
	}
	if c.RPCRateLimit.Burst == 0 {
		c.RPCRateLimit.Burst = chain.DefaultRPCBurst
	}
	if c.Feed.PollInterval < 0 || c.Feed.MaxBackoff < 0 {
		return fmt.Errorf("feed durations must not be negative")
	}
	if c.MaxOpenTasks < 0 || c.Cache.TaskTTL < 0 || c.Cache.MaxTasks < 0 || c.ApprovalsLookback < 0 ||
		c.Reclaim.Lookback < 0 || c.Reclaim.Max < 0 || c.Reclaim.Interval < 0 || c.PollInterval < 0 {
		return fmt.Errorf("maxOpenTasks, cache, approvalsLookback, reclaim and pollInterval must not be negative")
	}
	if iv := time.Duration(c.Reclaim.Interval); iv > 0 && (iv < time.Minute || c.Reclaim.Signer == "" || c.Escrow == "") {
		return fmt.Errorf("reclaim.interval %v: want at least 1m, with reclaim.signer and escrow set", iv)
	}
	for name, sc := range c.Signers {
		n := 0
		for _, set := range []bool{sc.SessionFile != "", sc.MnemonicFile != "", sc.Keybase != nil} {
			if set {
				n++
			}
		}
		if n != 1 {
			return fmt.Errorf("signer %q: set exactly one of sessionFile, mnemonicFile and keybase", name)
		}
		if sc.SessionFile != "" && sc.Master != "" {
			return fmt.Errorf("signer %q: a session file names its master; drop master", name)
		}
		if sc.Managed && sc.SessionFile == "" {
			return fmt.Errorf("signer %q: managed needs sessionFile", name)
		}
		if sc.Master != "" {
			if _, err := crypto.AddressFromBech32(sc.Master); err != nil {
				return fmt.Errorf("signer %q master: %w", name, err)
			}
		}
	}
	plainOK := c.ChainID == "dev"
	for _, ac := range c.Agents {
		plainOK = plainOK || ac.TCK
	}
	seen := map[string]bool{}
	managedBy := map[string]string{}
	for _, cc := range c.Clients {
		if cc.Name == "" || seen[cc.Name] {
			return fmt.Errorf("client name %q: empty or duplicate", cc.Name)
		}
		seen[cc.Name] = true
		if c.Signers[cc.Signer].Managed {
			if other, ok := managedBy[cc.Signer]; ok {
				return fmt.Errorf("clients %s and %s share managed signer %q", other, cc.Name, cc.Signer)
			}
			managedBy[cc.Signer] = cc.Name
			if !validName(cc.Name) {
				return fmt.Errorf("client %s: a managed client's name must match [A-Za-z0-9_.-]{1,64}", cc.Name)
			}
		}
		if _, ok := c.Signers[cc.Signer]; !ok {
			return fmt.Errorf("client %s: signer %q not configured", cc.Name, cc.Signer)
		}
		if sc := c.Signers[cc.Signer]; sc.SessionFile == "" && sc.Master == "" && !plainOK {
			return fmt.Errorf("client %s: signer %q is a plain key, not a session key: set master (or use a sessionFile); plain keys are only allowed on chain dev or with a tck agent", cc.Name, cc.Signer)
		}
		if (cc.TokenSHA256 == "") == (cc.TokenEnv == "") {
			return fmt.Errorf("client %s: set exactly one of tokenSHA256 and tokenEnv", cc.Name)
		}
	}
	seen = map[string]bool{}
	for i := range c.Agents {
		ac := &c.Agents[i]
		if ac.Name == "" || seen[ac.Name] || strings.ContainsAny(ac.Name, "/{}") {
			return fmt.Errorf("agent name %q: empty, duplicate or not a path segment", ac.Name)
		}
		seen[ac.Name] = true
		if ac.Kind == "" {
			ac.Kind = a2a.KindRealm
		}
		if ac.Kind != a2a.KindRealm && ac.Kind != a2a.KindApprovals {
			return fmt.Errorf("agent %s: kind %q, want realm or approvals", ac.Name, ac.Kind)
		}
		if ac.Realm, err = sub("agent "+ac.Name+" realm", ac.Realm); err != nil {
			return err
		}
		if !strings.HasPrefix(ac.Realm, "gno.land/r/") {
			return fmt.Errorf("agent %s: realm %q is not a gno.land/r/ path", ac.Name, ac.Realm)
		}
		if ac.Paid && c.Escrow == "" {
			return fmt.Errorf("agent %s is paid: set escrow", ac.Name)
		}
	}
	if c.Default != "" && !seen[c.Default] {
		return fmt.Errorf("default agent %q not configured", c.Default)
	}
	if c.Web != nil && c.Escrow == "" {
		return fmt.Errorf("web needs escrow")
	}
	if c.Web != nil && c.Web.Push != nil && (c.Web.Push.VAPIDFile == "" || c.Web.Push.Subject == "") {
		return fmt.Errorf("web.push needs vapidFile and subject")
	}
	refs := []struct{ field, name string }{{"sessions.master", c.Sessions.Master}, {"reclaim.signer", c.Reclaim.Signer}}
	if c.Inference != nil {
		refs = append(refs, struct{ field, name string }{"inference.operator", c.Inference.Operator})
	}
	for _, ref := range refs {
		if _, ok := c.Signers[ref.name]; ref.name != "" && !ok {
			return fmt.Errorf("%s: signer %q not configured", ref.field, ref.name)
		}
		if c.Signers[ref.name].Managed {
			return fmt.Errorf("%s: signer %q is managed; it belongs to its client", ref.field, ref.name)
		}
	}
	if len(managedBy) > 0 && c.Namespace == "" {
		return fmt.Errorf("managed signers need namespace (or an escrow under gno.land/r/<g1 address>/): AllowPaths is vm/exec:gno.land/r/<ns>")
	}
	if err := c.validateInference(); err != nil {
		return err
	}
	if err := c.validateERC8004(); err != nil {
		return err
	}
	if err := c.validateDemo(); err != nil {
		return err
	}
	if c.BaseURL == "" {
		c.BaseURL = "http://" + c.Listen
	}
	if c.Sessions.Dir == "" {
		c.Sessions.Dir = "sessions"
	}
	if c.Reclaim.Lookback == 0 {
		c.Reclaim.Lookback = 100000
	}
	if c.Reclaim.Max == 0 {
		c.Reclaim.Max = 20
	}
	return nil
}

func (c *config) validateInference() error {
	ic := c.Inference
	if ic == nil {
		return nil
	}
	if ic.Agent == "" {
		ic.Agent = "inference"
	}
	var agent *agentConfig
	for i := range c.Agents {
		if c.Agents[i].Name == ic.Agent {
			agent = &c.Agents[i]
		}
	}
	switch {
	case agent == nil || agent.Kind != a2a.KindRealm || !agent.Paid:
		return fmt.Errorf("inference.agent %q: want a configured paid realm agent", ic.Agent)
	case ic.Operator == "":
		return fmt.Errorf("inference.operator: set the signer of the realm's operator")
	case ic.Facilitator == "" || ic.ReceiptKeyFile == "":
		return fmt.Errorf("inference: facilitator and receiptKeyFile are required")
	case ic.LLM.BaseURL == "" || ic.LLM.Model == "":
		return fmt.Errorf("inference.llm: baseURL and model are required")
	case ic.LLM.APIKeyEnv != "" && ic.LLM.APIKeyFile != "":
		return fmt.Errorf("inference.llm: set at most one of apiKeyEnv and apiKeyFile")
	case ic.HoldWindow < 0 || ic.LLM.Timeout < 0 || ic.LLM.MaxTokens < 0:
		return fmt.Errorf("inference: holdWindow, llm.timeout and llm.maxTokens must not be negative")
	}
	if _, ok := c.Signers[ic.Operator]; !ok {
		return fmt.Errorf("inference.operator: signer %q not configured", ic.Operator)
	}
	window, timeout := time.Duration(ic.HoldWindow), time.Duration(ic.LLM.Timeout)
	if window == 0 {
		window = authcapture.DefaultHoldWindow
	}
	if timeout == 0 {
		timeout = infer.DefaultLLMTimeout
	}
	if min := infer.MinHoldWindow(timeout); window < min {
		return fmt.Errorf("inference.holdWindow %s: want at least %s, twice the realm's 60s MarkPaid margin plus llm.timeout", window, min)
	}
	return nil
}

// agentsRealm is the r/agents path.
func (c *config) agentsRealm() string {
	if e := c.ERC8004; e != nil && e.AgentsRealm != "" {
		return e.AgentsRealm
	}
	if c.Namespace == "" {
		return ""
	}
	return c.defaultAgentsRealm()
}

// defaultAgentsRealm is r/agents in the namespace, at the escrow's path
// version (v0 without an escrow).
func (c *config) defaultAgentsRealm() string {
	v := "v0"
	if i := strings.LastIndex(c.Escrow, "/behalf/"); i >= 0 {
		v = c.Escrow[i+len("/behalf/"):]
	}
	return "gno.land/r/" + c.Namespace + "/agents/" + v
}

// agentRealm is the realm of the named agent, "" when none.
func (c *config) agentRealm(name string) string {
	for _, a := range c.Agents {
		if a.Name == name {
			return a.Realm
		}
	}
	return ""
}

// payURL is the paid endpoint of agent, or "" when it has none.
func (c *config) payURL(agent string) string {
	if c.Inference == nil || c.Inference.Agent != agent {
		return ""
	}
	return strings.TrimSuffix(c.BaseURL, "/") + "/pay/" + agent
}

// mppURL is the MPP gno charge endpoint of agent, or "" when it has none.
func (c *config) mppURL(agent string) string {
	if c.Inference == nil || c.Inference.Agent != agent {
		return ""
	}
	return strings.TrimSuffix(c.BaseURL, "/") + "/mpp/" + agent
}

// receiptPub is the paid service's receipt public key (base64), "" without
// an inference section.
func (c *config) receiptPub() (string, error) {
	if c.Inference == nil {
		return "", nil
	}
	bz, err := session.ReadSecretFile(c.path(c.Inference.ReceiptKeyFile))
	if err != nil {
		return "", fmt.Errorf("inference.receiptKeyFile: %w", err)
	}
	key, err := infer.ParseKey(string(bz))
	if err != nil {
		return "", fmt.Errorf("inference.receiptKeyFile: %w", err)
	}
	return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)), nil
}

// inferConfig reads the inference service's keys; Chain, Inputs and Logger
// are the caller's.
func (c *config) inferConfig() (infer.Config, error) {
	ic := c.Inference
	realm := c.agentRealm(ic.Agent)
	op, err := c.signer(ic.Operator)
	if err != nil {
		return infer.Config{}, fmt.Errorf("inference.operator: %w", err)
	}
	bz, err := session.ReadSecretFile(c.path(ic.ReceiptKeyFile))
	if err != nil {
		return infer.Config{}, fmt.Errorf("inference.receiptKeyFile: %w", err)
	}
	key, err := infer.ParseKey(string(bz))
	if err != nil {
		return infer.Config{}, fmt.Errorf("inference.receiptKeyFile: %w", err)
	}
	var secret []byte
	if ic.SecretFile != "" {
		if secret, err = session.ReadSecretFile(c.path(ic.SecretFile)); err != nil {
			return infer.Config{}, fmt.Errorf("inference.secretFile: %w", err)
		}
		if secret = []byte(strings.TrimSpace(string(secret))); len(secret) < 32 {
			return infer.Config{}, fmt.Errorf("inference.secretFile: want at least 32 bytes")
		}
	}
	apiKey := ""
	switch {
	case ic.LLM.APIKeyEnv != "":
		apiKey = os.Getenv(ic.LLM.APIKeyEnv)
		if apiKey == "" {
			return infer.Config{}, fmt.Errorf("inference.llm: $%s is empty", ic.LLM.APIKeyEnv)
		}
	case ic.LLM.APIKeyFile != "":
		bz, err := session.ReadSecretFile(c.path(ic.LLM.APIKeyFile))
		if err != nil {
			return infer.Config{}, fmt.Errorf("inference.llm.apiKeyFile: %w", err)
		}
		apiKey = strings.TrimSpace(string(bz))
	}
	opts := chain.TxOpts{GasFee: c.Gas.Fee, GasWanted: c.Gas.Wanted}
	return infer.Config{
		Agent: ic.Agent, Realm: realm, Escrow: c.Escrow, Network: "gno:" + c.ChainID,
		Operator: op, TxOpts: opts, ReceiptKey: key,
		LLM:         &infer.OpenAI{BaseURL: ic.LLM.BaseURL, Model: ic.LLM.Model, APIKey: apiKey, MaxTokens: ic.LLM.MaxTokens},
		LLMTimeout:  time.Duration(ic.LLM.Timeout),
		Facilitator: x402http.NewHTTPFacilitatorClient(&x402http.FacilitatorConfig{URL: ic.Facilitator}),
		HoldWindow:  time.Duration(ic.HoldWindow), Secret: secret,
		ResultURL: c.payURL(ic.Agent),
	}, nil
}

// devNamespace is gnodev's test1 account, the local deployer.
const devNamespace = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"

func validAddress(s string) bool {
	_, err := crypto.AddressFromBech32(s)
	return err == nil
}

// namespaceOf returns <ns> of gno.land/r/<ns>/..., or "".
func namespaceOf(pkg string) string {
	rest, ok := strings.CutPrefix(pkg, "gno.land/r/")
	if !ok {
		return ""
	}
	ns, _, _ := strings.Cut(rest, "/")
	return ns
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
	case sc.SessionFile != "":
		kf, err := session.ReadKeyFile(c.path(sc.SessionFile))
		if err != nil {
			return chain.Signer{}, fmt.Errorf("signer %q: %w", name, err)
		}
		if kf.ChainID != "" && kf.ChainID != c.ChainID {
			return chain.Signer{}, fmt.Errorf("signer %q: session key is for chain %s, not %s", name, kf.ChainID, c.ChainID)
		}
		return kf.Signer()
	case sc.MnemonicFile != "":
		var bz []byte
		if bz, err = session.ReadSecretFile(c.path(sc.MnemonicFile)); err != nil {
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
			bz, err := session.ReadSecretFile(c.path(sc.Keybase.PasswordFile))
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

// managedSizing is what every managed session's spend limit pays for, at
// the bridge's gas fee, +20 %.
var managedSizing = session.Sizing{Authorizes: 10, Approvals: 2, Calls: 20, CallBytes: 2000, MarginPct: 20}

// demoActionsAfforded is how many demo actions a managed session pays for:
// each places at most one hold and makes at most two other calls (submit,
// cancel). demo.perHour may not exceed it.
func demoActionsAfforded() int {
	return min(managedSizing.Authorizes, managedSizing.Calls/2)
}

func (c *config) managedSpend() (int64, error) {
	fee, err := c.gasFee()
	if err != nil {
		return 0, err
	}
	sz := managedSizing
	sz.GasFee = fee
	return sz.SpendLimit()
}

// sessionManager is nil without managed clients; bind is called once the
// A2A server exists.
func (c *config) sessionManager(ch session.Chain, bind func(string, chain.Signer, chain.Signer) error, log *slog.Logger) (*session.Manager, error) {
	var agents []session.ManagedAgent
	for _, cc := range c.Clients {
		if sc := c.Signers[cc.Signer]; sc.Managed {
			a := session.ManagedAgent{Name: cc.Name, Label: cc.Label, File: c.path(sc.SessionFile)}
			if d := c.Demo; d != nil && d.Enabled && d.Client == cc.Name {
				a.OwnerMaxTTL, a.Owners = time.Duration(d.KeyTTL), d.Owners
				a.PerOwner, a.OwnersOnly = true, !d.OpenBinding
			}
			agents = append(agents, a)
		}
	}
	if len(agents) == 0 {
		return nil, nil
	}
	limit, err := c.managedSpend()
	if err != nil {
		return nil, err
	}
	return session.NewManager(session.ManagerConfig{
		Chain: ch, ChainID: c.ChainID, Namespace: c.Namespace, SpendLimit: limit, Agents: agents, Bind: bind, Logger: log,
	})
}

// serverConfig reads the clients' keys; m holds the managed ones (nil when
// there are none).
func (c *config) serverConfig(m *session.Manager) (a2a.Config, error) {
	out := a2a.Config{
		BaseURL: c.BaseURL, ChainID: c.ChainID, Escrow: c.Escrow, Default: c.Default,
		PollInterval: time.Duration(c.PollInterval), AllowPrivatePush: c.AllowPrivatePush,
		RateLimit:    a2a.RateLimit{PerSecond: c.RateLimit.PerSecond, Burst: c.RateLimit.Burst},
		MaxOpenTasks: c.MaxOpenTasks,
		TaskTTL:      time.Duration(c.Cache.TaskTTL), MaxTasks: c.Cache.MaxTasks,
		ApprovalsLookback: c.ApprovalsLookback,
	}
	for _, cc := range c.Clients {
		h, err := tokenHash(cc)
		if err != nil {
			return a2a.Config{}, fmt.Errorf("client %s: %w", cc.Name, err)
		}
		if c.Signers[cc.Signer].Managed {
			if m == nil {
				return a2a.Config{}, fmt.Errorf("client %s: managed signer without a session manager", cc.Name)
			}
			s, _, err := m.Signer(cc.Name)
			if err != nil {
				return a2a.Config{}, fmt.Errorf("client %s: %w", cc.Name, err)
			}
			keys, err := m.Signers(cc.Name)
			if err != nil {
				return a2a.Config{}, fmt.Errorf("client %s: %w", cc.Name, err)
			}
			out.Clients = append(out.Clients, a2a.ClientConfig{Name: cc.Name, TokenHash: h, Signer: s, Keys: keys, Managed: true})
			continue
		}
		s, err := c.signer(cc.Signer)
		if err != nil {
			return a2a.Config{}, fmt.Errorf("client %s: %w", cc.Name, err)
		}
		out.Clients = append(out.Clients, a2a.ClientConfig{Name: cc.Name, TokenHash: h, Signer: s})
	}
	receiptKey, err := c.receiptPub()
	if err != nil {
		return a2a.Config{}, err
	}
	for _, ac := range c.Agents {
		a := a2a.AgentConfig{Name: ac.Name, Realm: ac.Realm, Kind: ac.Kind, Paid: ac.Paid, TCK: ac.TCK, PayURL: c.payURL(ac.Name), MPPURL: c.mppURL(ac.Name)}
		if a.PayURL != "" {
			a.ReceiptKey = receiptKey
		}
		out.Agents = append(out.Agents, a)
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

func (c *config) validateERC8004() error {
	e := c.ERC8004
	if e == nil {
		return nil
	}
	if !erc8004.RegistryPattern.MatchString(e.Registry) {
		return fmt.Errorf("erc8004.registry %q: want eip155:<chain>:0x<address>", e.Registry)
	}
	if e.AgentsRealm == "" {
		if c.Namespace == "" {
			return fmt.Errorf("erc8004: set agentsRealm or namespace")
		}
		e.AgentsRealm = c.defaultAgentsRealm()
	}
	realms := map[string]bool{}
	for _, ac := range c.Agents {
		realms[ac.Name] = ac.Kind == a2a.KindRealm
	}
	if !strings.HasPrefix(e.Registry, "eip155:84532:") {
		return fmt.Errorf("erc8004.registry %q: only Base Sepolia (eip155:84532) is supported", e.Registry)
	}
	ids := map[uint64]string{}
	for name, id := range e.Agents {
		if !realms[name] || id == 0 {
			return fmt.Errorf("erc8004.agents[%s]: want a configured realm agent and a positive id", name)
		}
		if other, dup := ids[id]; dup {
			return fmt.Errorf("erc8004.agents: %s and %s share id %d", other, name, id)
		}
		ids[id] = name
	}
	return nil
}

// erc8004Agents are the agents with a served ERC-8004 registration file.
func (c *config) erc8004Agents() map[string]uint64 {
	if c.ERC8004 == nil {
		return nil
	}
	return c.ERC8004.Agents
}

func (c *config) validateDemo() error {
	d := c.Demo
	if d == nil || !d.Enabled {
		return nil
	}
	var cc *clientConfig
	for i := range c.Clients {
		if c.Clients[i].Name == d.Client {
			cc = &c.Clients[i]
		}
	}
	switch {
	case cc == nil || !c.Signers[cc.Signer].Managed:
		return fmt.Errorf("demo.client %q: want a managed client", d.Client)
	case c.Inference == nil:
		return fmt.Errorf("demo needs the inference section: the demo agent hires it")
	case c.Web == nil || c.Web.App == nil || !c.Web.App.Enabled:
		return fmt.Errorf("demo needs web.app enabled")
	case d.PerHour < 0:
		return fmt.Errorf("demo.perHour must not be negative")
	case d.PerHour > demoActionsAfforded():
		return fmt.Errorf("demo.perHour %d: a managed session's spend limit pays for %d actions", d.PerHour, demoActionsAfforded())
	case d.Payee != "" && !validAddress(d.Payee) && !strings.HasPrefix(d.Payee, "gno.land/r/"):
		return fmt.Errorf("demo.payee %q: want a g1 address or a gno.land/r/ realm path", d.Payee)
	case d.InjectionPayee != "" && !validAddress(d.InjectionPayee):
		return fmt.Errorf("demo.injectionPayee %q: want a g1 address", d.InjectionPayee)
	case d.KeyTTL < 0 || time.Duration(d.KeyTTL) > time.Duration(std.MaxSessionDuration)*time.Second:
		return fmt.Errorf("demo.keyTTL %v: want at most the chain's %v", time.Duration(d.KeyTTL), time.Duration(std.MaxSessionDuration)*time.Second)
	}
	for _, o := range d.Owners {
		if !validAddress(o) {
			return fmt.Errorf("demo.owners: %q is not a g1 address", o)
		}
	}
	return nil
}

// erc8004Server is nil without an erc8004 section; BaseURL must be final.
func (c *config) erc8004Server(r erc8004.Renderer) (*erc8004.Server, error) {
	e := c.ERC8004
	if e == nil {
		return nil, nil
	}
	cfg := erc8004.Config{Chain: r, AgentsRealm: e.AgentsRealm, BaseURL: c.BaseURL, ChainID: c.ChainID, Registry: e.Registry, Image: e.Image}
	for _, ac := range c.Agents {
		if ac.Kind == a2a.KindRealm {
			cfg.Agents = append(cfg.Agents, erc8004.Agent{Name: ac.Name, Realm: ac.Realm, AgentID: e.Agents[ac.Name],
				X402: c.payURL(ac.Name) != "", MPP: c.mppURL(ac.Name)})
		}
	}
	return erc8004.New(cfg)
}
