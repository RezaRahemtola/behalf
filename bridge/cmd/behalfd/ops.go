package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/reclaim"
	"behalf/bridge/internal/session"
)

const defaultGasFee = 100000 // ugnot; chain.Client's default fee

func (c *config) chainClient() (*chain.Client, error) {
	var opts []chain.Option
	if c.Gas.Fee != "" {
		opts = append(opts, chain.WithGas(c.Gas.Fee, c.Gas.Wanted))
	}
	opts = append(opts, chain.WithLimiter(chain.NewLimiter(c.RPCRateLimit.PerSecond, c.RPCRateLimit.Burst, time.Duration(c.Feed.MaxBackoff))))
	return chain.New(c.RPC, c.ChainID, opts...)
}

// eventFeed is the process's chain event feed.
func (c *config) eventFeed(cl *chain.Client, log *slog.Logger) (*events.Feed, error) {
	return events.New(events.Config{
		IndexerWS: c.IndexerWS, Blocks: events.RPCBlocks{RPC: cl.RPC()}, Logger: log,
		PollInterval: time.Duration(c.Feed.PollInterval), MaxBackoff: time.Duration(c.Feed.MaxBackoff),
	})
}

// gasFee is the ugnot fee of one tx signed by the bridge's defaults.
func (c *config) gasFee() (int64, error) {
	if c.Gas.Fee == "" {
		return defaultGasFee, nil
	}
	coin, err := std.ParseCoin(c.Gas.Fee)
	if err != nil || coin.Denom != "ugnot" {
		return 0, fmt.Errorf("gas.fee %q: want <n>ugnot", c.Gas.Fee)
	}
	return coin.Amount, nil
}

func sessionCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: behalfd session create|list|revoke|size|unbind [flags]")
		return 2
	}
	switch args[0] {
	case "create":
		return sessionCreate(args[1:], stdout, stderr)
	case "list":
		return sessionList(args[1:], stdout, stderr)
	case "revoke":
		return sessionRevoke(args[1:], stdout, stderr)
	case "size":
		return sessionSize(args[1:], stdout, stderr)
	case "unbind":
		return sessionUnbind(args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, "usage: behalfd session create|list|revoke|size|unbind [flags]")
	return 2
}

type sizingFlags struct {
	authorizes, ap2, approvals, calls *int
	callBytes, margin, authFee        *int64
}

func addSizing(fs *flag.FlagSet) sizingFlags {
	return sizingFlags{
		authorizes: fs.Int("authorizes", 20, "expected Authorize calls placing a hold"),
		ap2:        fs.Int("ap2-authorizes", 0, "expected AuthorizeAP2 calls placing a hold"),
		approvals:  fs.Int("approvals", 5, "expected Authorize calls opening an approval request"),
		calls:      fs.Int("calls", 20, "expected other txs (SubmitTask, CancelTask, ...)"),
		callBytes:  fs.Int64("call-bytes", 2000, "state growth per other tx, in bytes"),
		margin:     fs.Int64("margin", 20, "percent added on top"),
		authFee:    fs.Int64("authorize-gas-fee", 0, "ugnot fee of an Authorize tx signed by another client, e.g. the x402 TypeScript client's 2 × gasWanted × gas price (default: the gas fee)"),
	}
}

func (f sizingFlags) sizing(gasFee int64) session.Sizing {
	return session.Sizing{Authorizes: *f.authorizes, AuthorizesAP2: *f.ap2, Approvals: *f.approvals, Calls: *f.calls,
		CallBytes: *f.callBytes, GasFee: gasFee, AuthorizeFee: *f.authFee, MarginPct: *f.margin}
}

func (f sizingFlags) describe(gasFee int64) string {
	d := fmt.Sprintf("%d Authorize, %d approval requests, %d other calls of %d bytes, %dugnot gas each, +%d%%",
		*f.authorizes, *f.approvals, *f.calls, *f.callBytes, gasFee, *f.margin)
	if *f.ap2 != 0 {
		d += fmt.Sprintf(", %d AuthorizeAP2", *f.ap2)
	}
	if *f.authFee != 0 {
		d += fmt.Sprintf(" (Authorize gas %dugnot)", *f.authFee)
	}
	return d
}

func gnot(ugnot int64) string { return fmt.Sprintf("%d.%06d GNOT", ugnot/1e6, ugnot%1e6) }

// opsConfig parses fs and loads -config.
func opsConfig(fs *flag.FlagSet, args []string, stderr io.Writer, usage string) (*config, bool) {
	path := fs.String("config", "behalfd.json", "config file")
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:", usage)
		return nil, false
	}
	cfg, err := loadConfig(*path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return nil, false
	}
	return cfg, true
}

func (c *config) masterSigner(name string) (chain.Signer, error) {
	if name == "" {
		name = c.Sessions.Master
	}
	if name == "" {
		return chain.Signer{}, errors.New("no master signer: pass -master or set sessions.master")
	}
	s, err := c.signer(name)
	if err != nil {
		return chain.Signer{}, err
	}
	if s.IsSession() {
		return chain.Signer{}, fmt.Errorf("signer %q is a session key; the master must be the account's own key", name)
	}
	return s, nil
}

func sessionSize(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("session size", flag.ContinueOnError)
	sz := addSizing(fs)
	gas := fs.Int64("gas-fee", defaultGasFee, "ugnot per tx")
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	limit, err := sz.sizing(*gas).SpendLimit()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	fmt.Fprintf(stdout, "%dugnot (%s): %s\n", limit, gnot(limit), sz.describe(*gas))
	return 0
}

func sessionCreate(args []string, stdout, stderr io.Writer) int {
	const usage = "behalfd session create -config <file> -name <agent> [-master <signer>] [-ttl 168h] [-out <file>] [sizing flags | -spend-limit <ugnot>]"
	fs := flag.NewFlagSet("session create", flag.ContinueOnError)
	name := fs.String("name", "", "agent the key is for; names the key file")
	master := fs.String("master", "", "signer of the account the session belongs to (default sessions.master)")
	ttl := fs.Duration("ttl", 7*24*time.Hour, "session lifetime")
	out := fs.String("out", "", "key file to create (default <sessions.dir>/<name>.json)")
	fixed := fs.Int64("spend-limit", 0, "lifetime SpendLimit in ugnot instead of the sizing flags")
	sz := addSizing(fs)
	cfg, ok := opsConfig(fs, args, stderr, usage)
	if !ok {
		return 2
	}
	if !validName(*name) {
		fmt.Fprintln(stderr, "-name: want [A-Za-z0-9_.-]{1,64}")
		return 2
	}
	if cfg.Namespace == "" {
		fmt.Fprintln(stderr, "set namespace (or an escrow under gno.land/r/<ns>/) in the config: AllowPaths is vm/exec:gno.land/r/<ns>")
		return 2
	}
	gas, err := cfg.gasFee()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	limit, how := *fixed, "fixed"
	if limit == 0 {
		if limit, err = sz.sizing(gas).SpendLimit(); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		how = sz.describe(gas)
	}
	path := *out
	if path == "" {
		path = filepath.Join(cfg.path(cfg.Sessions.Dir), *name+".json")
	}
	ms, err := cfg.masterSigner(*master)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	c, err := cfg.chainClient()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	kf, err := session.Create(ctx, c, ms, session.Request{
		Name: *name, ChainID: cfg.ChainID, Namespace: cfg.Namespace, TTL: *ttl, SpendLimit: limit, Out: path,
	})
	if err != nil {
		fmt.Fprintln(stderr, "session create:", err)
		return 1
	}
	rel := path
	if r, err := filepath.Rel(cfg.dir, path); err == nil && !strings.HasPrefix(r, "..") {
		rel = r
	}
	fmt.Fprintf(stdout, "session %s for %s\n", kf.Address, kf.Name)
	fmt.Fprintf(stdout, "  master       %s\n", kf.Master)
	fmt.Fprintf(stdout, "  allow paths  %s\n", strings.Join(kf.AllowPaths, ", "))
	fmt.Fprintf(stdout, "  spend limit  %s = %s (%s)\n", kf.SpendLimit, gnot(limit), how)
	fmt.Fprintf(stdout, "  expires      %s\n", time.Unix(kf.ExpiresAt, 0).UTC().Format(time.RFC3339))
	fmt.Fprintf(stdout, "  key file     %s (0600; holds the secret key)\n", path)
	fmt.Fprintf(stdout, "config: \"signers\": {%q: {\"sessionFile\": %q}}\n", kf.Name, rel)
	return 0
}

func validName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-') {
			return false
		}
	}
	return s != "." && s != ".."
}

// localKeys maps session addresses to the key files in sessions.dir.
func (c *config) localKeys() map[string]string {
	out := map[string]string{}
	paths, _ := filepath.Glob(filepath.Join(c.path(c.Sessions.Dir), "*.json"))
	for _, p := range paths {
		if kf, err := session.ReadKeyFile(p); err == nil {
			out[kf.Address] = filepath.Base(p)
		}
	}
	return out
}

func sessionList(args []string, stdout, stderr io.Writer) int {
	const usage = "behalfd session list -config <file> [-master <signer> | -account <g1...>]"
	fs := flag.NewFlagSet("session list", flag.ContinueOnError)
	master := fs.String("master", "", "signer whose account is listed (default sessions.master)")
	account := fs.String("account", "", "account address, instead of a signer")
	cfg, ok := opsConfig(fs, args, stderr, usage)
	if !ok {
		return 2
	}
	var addr crypto.Address
	var err error
	if *account != "" {
		addr, err = crypto.AddressFromBech32(*account)
	} else {
		var s chain.Signer
		if s, err = cfg.masterSigner(*master); err == nil {
			addr = s.Caller()
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	c, err := cfg.chainClient()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	now, err := c.BlockTime(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ss, err := c.Sessions(ctx, addr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].ExpiresAt < ss[j].ExpiresAt })
	local := cfg.localKeys()
	fmt.Fprintf(stdout, "%s: %d of %d sessions (expired ones count until revoked)\n", addr, len(ss), session.MaxSessions)
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ADDRESS\tSTATUS\tEXPIRES\tSPENT/LIMIT\tTXS\tALLOW PATHS\tKEY FILE")
	for _, s := range ss {
		st, exp := "active", "never"
		if s.ExpiresAt != 0 {
			exp = time.Unix(s.ExpiresAt, 0).UTC().Format(time.RFC3339)
		}
		if s.Expired(now) {
			st = "expired"
		}
		used, limit := s.SpendUsed.AmountOf("ugnot"), s.SpendLimit.AmountOf("ugnot")
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s/%s\t%d\t%s\t%s\n", s.Address, st, exp, gnot(used), gnot(limit), s.Sequence,
			strings.Join(s.AllowPaths, ","), local[s.Address.String()])
	}
	tw.Flush()
	return 0
}

func sessionRevoke(args []string, stdout, stderr io.Writer) int {
	const usage = "behalfd session revoke -config <file> (-address <g1...> | -name <agent>) [-master <signer>]"
	fs := flag.NewFlagSet("session revoke", flag.ContinueOnError)
	master := fs.String("master", "", "signer of the account (default sessions.master)")
	address := fs.String("address", "", "session address")
	name := fs.String("name", "", "agent whose key file in sessions.dir names the session")
	cfg, ok := opsConfig(fs, args, stderr, usage)
	if !ok {
		return 2
	}
	if (*address == "") == (*name == "") {
		fmt.Fprintln(stderr, "usage:", usage)
		return 2
	}
	if *name != "" {
		if !validName(*name) {
			fmt.Fprintln(stderr, "-name: want [A-Za-z0-9_.-]{1,64}")
			return 2
		}
		kf, err := session.ReadKeyFile(filepath.Join(cfg.path(cfg.Sessions.Dir), *name+".json"))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		*address = kf.Address
	}
	addr, err := crypto.AddressFromBech32(*address)
	if err != nil {
		fmt.Fprintln(stderr, "-address:", err)
		return 2
	}
	ms, err := cfg.masterSigner(*master)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	c, err := cfg.chainClient()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := session.Revoke(ctx, c, ms, addr, chain.TxOpts{}); err != nil {
		fmt.Fprintln(stderr, "session revoke:", err)
		return 1
	}
	fmt.Fprintf(stdout, "revoked session %s of %s\n", addr, ms.Caller())
	fmt.Fprintln(stdout, "now remove its signers entry (and the clients entry using it) from the config and delete its key file in", cfg.path(cfg.Sessions.Dir))
	return 0
}

// sessionUnbind frees a managed client: it deletes its key file and its
// waiting keys. The owner's session stays on chain until they revoke it.
func sessionUnbind(args []string, stdout, stderr io.Writer) int {
	const usage = "behalfd session unbind -config <file> -name <managed client> [-yes]"
	fs := flag.NewFlagSet("session unbind", flag.ContinueOnError)
	name := fs.String("name", "", "managed client to free")
	yes := fs.Bool("yes", false, "delete; without it only list what would be deleted")
	cfg, ok := opsConfig(fs, args, stderr, usage)
	if !ok {
		return 2
	}
	var agent *session.ManagedAgent
	for _, cc := range cfg.Clients {
		if sc := cfg.Signers[cc.Signer]; cc.Name == *name && sc.Managed {
			agent = &session.ManagedAgent{Name: cc.Name, File: cfg.path(sc.SessionFile)}
		}
	}
	if agent == nil {
		fmt.Fprintf(stderr, "%q is not a managed client\n", *name)
		return 2
	}
	pending, _ := filepath.Glob(filepath.Join(session.PendingDir(agent.File), "*.json"))
	owned, _ := filepath.Glob(filepath.Join(session.OwnersDir(agent.File), "*.json"))
	files := append(pending, owned...)
	if kf, err := session.ReadKeyFile(agent.File); err == nil {
		fmt.Fprintf(stdout, "%s is bound to %s (session %s, expires %s)\n", agent.Name, kf.Master, kf.Address,
			time.Unix(kf.ExpiresAt, 0).UTC().Format(time.RFC3339))
		files = append(files, agent.File)
	}
	if len(files) == 0 {
		fmt.Fprintf(stdout, "%s has no key file and no waiting keys\n", agent.Name)
		return 0
	}
	if !*yes {
		for _, f := range files {
			fmt.Fprintln(stdout, "would delete", f)
		}
		fmt.Fprintln(stdout, "run again with -yes to delete them")
		return 2
	}
	removed, err := session.Unbind(*agent)
	for _, f := range removed {
		fmt.Fprintln(stdout, "deleted", f)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, "restart behalfd: a running bridge keeps the agent's key until then")
	return 0
}

// reclaimLoop is behalfd serve's reclaim sweep (reclaim.interval).
func (cfg *config) reclaimLoop(c reclaim.Chain, h reclaim.History, log *slog.Logger) (*reclaim.Loop, error) {
	s, err := cfg.signer(cfg.Reclaim.Signer)
	if err != nil {
		return nil, fmt.Errorf("reclaim.signer: %w", err)
	}
	l := &reclaim.Loop{Chain: c, Events: h, Signer: s, Escrow: cfg.Escrow, Interval: time.Duration(cfg.Reclaim.Interval),
		Lookback: cfg.Reclaim.Lookback, Max: cfg.Reclaim.Max, Logger: log}
	if ic := cfg.Inference; ic != nil {
		if l.Operator, err = cfg.signer(ic.Operator); err != nil {
			return nil, fmt.Errorf("inference.operator: %w", err)
		}
		l.Realm = cfg.agentRealm(ic.Agent)
	}
	return l, nil
}

func reclaimCmd(args []string, stdout, stderr io.Writer) int {
	const usage = "behalfd reclaim -config <file> [-signer <name>] [-lookback <blocks> | -from <height>] [-max N] [-dry-run]"
	fs := flag.NewFlagSet("reclaim", flag.ContinueOnError)
	signerName := fs.String("signer", "", "signer paying the Reclaim txs (default reclaim.signer)")
	lookback := fs.Int64("lookback", 0, "blocks searched back from the head (default reclaim.lookback)")
	from := fs.Int64("from", 0, "first height searched, instead of -lookback")
	maxN := fs.Int("max", 0, "holds reclaimed at most (default reclaim.max)")
	dry := fs.Bool("dry-run", false, "list what would be reclaimed; send nothing")
	cfg, ok := opsConfig(fs, args, stderr, usage)
	if !ok {
		return 2
	}
	if cfg.Escrow == "" {
		fmt.Fprintln(stderr, "set escrow in the config")
		return 2
	}
	if *lookback <= 0 {
		*lookback = cfg.Reclaim.Lookback
	}
	if *maxN <= 0 {
		*maxN = cfg.Reclaim.Max
	}
	var s chain.Signer
	if !*dry {
		if *signerName == "" {
			*signerName = cfg.Reclaim.Signer
		}
		if *signerName == "" {
			fmt.Fprintln(stderr, "no signer: pass -signer or set reclaim.signer (or use -dry-run)")
			return 2
		}
		var err error
		if s, err = cfg.signer(*signerName); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	c, err := cfg.chainClient()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer c.Close()
	feed, err := cfg.eventFeed(c, nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	head, err := feed.Head(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	start := head - *lookback + 1
	if *from > 0 {
		start = *from
	}
	evs, err := feed.History(ctx, cfg.Escrow, reclaim.HoldEvents, start, head)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ids := reclaim.Candidates(evs)
	fmt.Fprintf(stdout, "heights %d..%d: %d open holds by events\n", max(start, 1), head, len(ids))
	res, err := reclaim.Sweep(ctx, c, s, cfg.Escrow, ids, *maxN, *dry)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if ic := cfg.Inference; ic != nil {
		var op chain.Signer
		if !*dry {
			if op, err = cfg.signer(ic.Operator); err != nil {
				fmt.Fprintln(stderr, err)
				return 2
			}
		}
		res = append(res, reclaim.FailStranded(ctx, c, op, cfg.agentRealm(ic.Agent), res, *dry)...)
	}
	failed := 0
	for _, r := range res {
		line := fmt.Sprintf("%-13s %s", r.Action, r.ID)
		if r.Hold != nil {
			line += fmt.Sprintf("  grant %d  %s  deadline %s", r.Hold.Grant, gnot(r.Hold.Amount),
				time.Unix(r.Hold.Deadline, 0).UTC().Format(time.RFC3339))
		}
		if r.Detail != "" {
			line += "  (" + r.Detail + ")"
		}
		if r.TxHash != "" {
			line += "  tx " + r.TxHash
		}
		fmt.Fprintln(stdout, line)
		if r.Action == "failed" {
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}
