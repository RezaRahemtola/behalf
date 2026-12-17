// Command behalfd connects A2A agents and clients to the Behalf realms.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"

	"behalf/bridge/internal/a2a"
	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/demoagent"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/infer"
	"behalf/bridge/internal/web"
	"behalf/bridge/internal/webpush"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println("behalfd", version)
	case "serve":
		os.Exit(serve(os.Args[2:]))
	case "verify-card":
		os.Exit(verifyCard(os.Args[2:], os.Stdout, os.Stderr))
	case "vapid-keygen":
		os.Exit(vapidKeygen(os.Args[2:], os.Stdout, os.Stderr))
	case "receipt-keygen":
		os.Exit(receiptKeygen(os.Args[2:], os.Stdout, os.Stderr))
	case "session":
		os.Exit(sessionCmd(os.Args[2:], os.Stdout, os.Stderr))
	case "reclaim":
		os.Exit(reclaimCmd(os.Args[2:], os.Stdout, os.Stderr))
	case "mpp-pay":
		os.Exit(mppPay(os.Args[2:], os.Stdout, os.Stderr))
	case "ap2-authorize":
		os.Exit(ap2Authorize(os.Args[2:], os.Stdout, os.Stderr))
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  behalfd version
  behalfd serve -config <file.json>
  behalfd verify-card [-rpc URL] [-card URL] <realm path>
  behalfd vapid-keygen -out <vapid.json>
  behalfd receipt-keygen -out <receipt.key>
  behalfd session create -config <file> -name <agent> [-master <signer>] [-ttl 168h] [sizing flags]
  behalfd session list -config <file> [-master <signer> | -account <g1...>]
  behalfd session revoke -config <file> (-address <g1...> | -name <agent>) [-master <signer>]
  behalfd session unbind -config <file> -name <managed client> [-yes]
  behalfd session size [-authorizes N] [-approvals N] [-calls N] [-call-bytes B] [-gas-fee F] [-margin P]
  behalfd reclaim -config <file> [-signer <name>] [-lookback <blocks> | -from <height>] [-max N] [-dry-run]
  behalfd mpp-pay -key <session key file> -grant <gid> -escrow <behalf realm> -max-amount <ugnot> [-payee <realm>] [-rpc URL] <url>
  behalfd ap2-authorize -key <session key file> -escrow <behalf realm> -grant <gid> -payee <p> -amount <ugnot> -payment-id <id> -deadline <unix> [-ref <ref>] -closed <hex> -attestation <hex> [-rpc URL]`)
}

func serve(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	path := fs.String("config", "behalfd.json", "config file")
	fs.Parse(args)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cfg, err := loadConfig(*path)
	if err != nil {
		log.Error("config", "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, log); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("serve", "err", err)
		return 1
	}
	return 0
}

func run(ctx context.Context, cfg *config, log *slog.Logger) error {
	c, err := cfg.chainClient()
	if err != nil {
		return err
	}
	defer c.Close()
	if cfg.IndexerWS == "" && (cfg.ApprovalsLookback == 0 || cfg.ApprovalsLookback > 10000) {
		log.Warn("indexerWS is empty: the approvals backlog is scanned block by block over RPC; set indexerWS or lower approvalsLookback", "approvalsLookback", max(cfg.ApprovalsLookback, 50000))
	}
	feed, err := cfg.eventFeed(c, log)
	if err != nil {
		return err
	}
	var srv *a2a.Server
	mgr, err := cfg.sessionManager(c, func(n string, s, prev chain.Signer) error { return srv.BindKey(n, s, prev) }, log.With("service", "sessions"))
	if err != nil {
		return err
	}
	sc, err := cfg.serverConfig(mgr)
	if err != nil {
		return err
	}
	sc.Logger = log
	sc.Backlog = feed
	if srv, err = a2a.New(ctx, c, feed, sc); err != nil {
		return err
	}
	root := http.NewServeMux()
	var svc *infer.Service
	if cfg.Inference != nil {
		ic, err := cfg.inferConfig()
		if err != nil {
			return err
		}
		ic.Chain, ic.Inputs, ic.Logger = c, srv, log.With("service", "inference")
		if svc, err = infer.New(ic); err != nil {
			return err
		}
		prefix := "/pay/" + ic.Agent
		root.Handle(prefix+"/", http.StripPrefix(prefix, svc.Handler()))
		mppPrefix := "/mpp/" + ic.Agent
		root.Handle(mppPrefix+"/", http.StripPrefix(mppPrefix, svc.MPPHandler()))
	}
	wc, err := cfg.webConfig()
	if err != nil {
		return err
	}
	warnLocalRPC(log, wc, cfg.BaseURL)
	var pages *web.Server
	if wc != nil {
		wc.Logger = log
		managed := map[string]bool{}
		for _, cl := range sc.Clients {
			if cl.Signer.IsSession() && !cl.Managed {
				managed[cl.Signer.Key().String()] = true
			}
		}
		wc.Managed = func(a string) bool { return managed[a] || (mgr != nil && mgr.Managed(a)) }
		if mgr != nil {
			wc.BridgeAgents = mgr
		}
		wc.Cards = func(name string) any {
			if card := srv.Card(name); card != nil {
				return card
			}
			return nil
		}
		if d := cfg.Demo; d != nil && d.Enabled {
			agent, err := demoagent.New(demoagent.Config{
				Client: d.Client, Payee: d.Payee, Injection: d.InjectionPayee, Owners: d.Owners, Open: d.OpenBinding, PerHour: d.PerHour, Escrow: cfg.Escrow,
				InferenceAgent: cfg.Inference.Agent, InferenceRealm: cfg.agentRealm(cfg.Inference.Agent),
				HoldWindow:    time.Duration(cfg.Inference.HoldWindow),
				MinHoldWindow: infer.MinHoldWindow(cmp.Or(time.Duration(cfg.Inference.LLM.Timeout), infer.DefaultLLMTimeout)),
				TxOpts:        chain.TxOpts{GasFee: cfg.Gas.Fee, GasWanted: cfg.Gas.Wanted},
				Chain:         c, A2A: srv, Infer: svc, Signers: mgr,
			})
			if err != nil {
				return err
			}
			wc.Demo = agent
			switch {
			case d.OpenBinding:
				log.Warn("demo agent enabled with openBinding: any owner may give it a key, and anyone reaching the app can have it spend from grants naming that key, within their rules", "client", d.Client, "owners", d.Owners)
			case len(d.Owners) == 0:
				log.Warn("demo agent enabled with no demo.owners: it acts for nobody", "client", d.Client)
			default:
				log.Warn("demo agent enabled: anyone reaching the app can have it spend from the listed owners' grants naming its key, within their rules", "client", d.Client, "owners", d.Owners)
			}
		}
		if pages, err = web.New(feedHeight{c, feed}, feed, *wc); err != nil {
			return err
		}
		pages.Register(root)
	}
	reg, err := cfg.erc8004Server(c)
	if err != nil {
		return err
	}
	if reg != nil {
		reg.Register(root)
	}
	root.Handle("/", srv.Handler())
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	if iv := time.Duration(cfg.Reclaim.Interval); iv > 0 {
		l, err := cfg.reclaimLoop(c, feed, log.With("service", "reclaim"))
		if err != nil {
			return err
		}
		go l.Run(ctx)
	}
	hs := &http.Server{Handler: root, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 3)
	go func() { errc <- srv.Run(ctx) }()
	if pages != nil {
		go func() { errc <- pages.Run(ctx) }()
	}
	go func() { errc <- hs.Serve(ln) }()
	log.Info("serving", "listen", cfg.Listen, "base", cfg.BaseURL, "agents", len(cfg.Agents))
	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hs.Shutdown(sctx)
	return err
}

// verifyCard exits 0 when the realm's card matches its functions and docs
// (and the served card, with -card), 1 on any mismatch, 2 on errors.
func verifyCard(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify-card", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rpc := fs.String("rpc", "http://127.0.0.1:26657", "node RPC")
	cardURL := fs.String("card", "", "agent card URL served by the bridge, compared with the realm's card")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: behalfd verify-card [-rpc URL] [-card URL] <realm path>")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := chain.New(*rpc, "")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer c.Close()
	var served *sdk.AgentCard
	if *cardURL != "" {
		if served, err = fetchCard(ctx, *cardURL); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	r, err := a2a.VerifyCard(ctx, c, fs.Arg(0), served)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	for _, s := range r.OK {
		fmt.Fprintln(stdout, "ok      ", s)
	}
	for _, s := range r.Mismatches {
		fmt.Fprintln(stdout, "MISMATCH", s)
	}
	if len(r.Mismatches) > 0 {
		fmt.Fprintf(stdout, "%s: %d mismatch(es) (off-chain check of the card against vm/qfuncs and vm/qdoc)\n", r.Realm, len(r.Mismatches))
		return 1
	}
	fmt.Fprintf(stdout, "%s: card matches (off-chain check against vm/qfuncs and vm/qdoc)\n", r.Realm)
	return 0
}

func fetchCard(ctx context.Context, url string) (*sdk.AgentCard, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("card %s: HTTP %d", url, resp.StatusCode)
	}
	var card sdk.AgentCard
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil {
		return nil, fmt.Errorf("card %s: %w", url, err)
	}
	return &card, nil
}

// receiptKeygen writes a new ed25519 key for inference.receiptKeyFile; it
// never overwrites a file, since receipts are verified against its public key.
func receiptKeygen(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("receipt-keygen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "", "file to create (mode 0600)")
	if err := fs.Parse(args); err != nil || *out == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: behalfd receipt-keygen -out <receipt.key>")
		return 2
	}
	pub, err := infer.WriteKeyFile(*out)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, "public key:", pub)
	return 0
}

// vapidKeygen writes a new VAPID key pair for web.push.vapidFile; it never
// overwrites a file, since a new key silences every existing subscription.
func vapidKeygen(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vapid-keygen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "", "file to create (mode 0600)")
	if err := fs.Parse(args); err != nil || *out == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: behalfd vapid-keygen -out <vapid.json>")
		return 2
	}
	pub, priv, err := webpush.GenerateVAPID()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	bz, _ := json.MarshalIndent(vapidFile{PublicKey: pub, PrivateKey: priv}, "", "  ")
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if _, err := f.Write(append(bz, '\n')); err != nil {
		f.Close()
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := f.Close(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, "public key:", pub)
	return 0
}

// warnLocalRPC flags a browser-facing RPC no visitor can reach: the app hands
// rpcPublic to the visitor's wallet.
func warnLocalRPC(log *slog.Logger, wc *web.Config, baseURL string) {
	if wc == nil || wc.App == nil || localURL(wc.App.RPCPublic) == localURL(baseURL) {
		return
	}
	if localURL(wc.App.RPCPublic) {
		log.Warn("web.app.rpcPublic is a loopback or private address but baseURL is public: visitors' wallets cannot reach it", "rpcPublic", wc.App.RPCPublic)
	}
}

// localURL reports whether u's host is loopback, private or link-local.
func localURL(u string) bool {
	p, err := url.Parse(u)
	if err != nil {
		return false
	}
	h := p.Hostname()
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

// feedHeight is the chain client with Height served by the shared feed,
// which already follows the chain.
type feedHeight struct {
	*chain.Client
	feed *events.Feed
}

func (f feedHeight) Height(ctx context.Context) (int64, error) { return f.feed.Head(ctx) }
