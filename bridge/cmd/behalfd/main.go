// Command behalfd connects A2A agents and clients to the Behalf realms.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"

	"behalf/bridge/internal/a2a"
	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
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
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  behalfd version
  behalfd serve -config <file.json>
  behalfd verify-card [-rpc URL] [-card URL] <realm path>`)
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
	var opts []chain.Option
	if cfg.Gas.Fee != "" {
		opts = append(opts, chain.WithGas(cfg.Gas.Fee, cfg.Gas.Wanted))
	}
	c, err := chain.New(cfg.RPC, cfg.ChainID, opts...)
	if err != nil {
		return err
	}
	defer c.Close()
	feed, err := events.New(events.Config{IndexerWS: cfg.IndexerWS, Blocks: events.RPCBlocks{RPC: c.RPC()}, Logger: log})
	if err != nil {
		return err
	}
	sc, err := cfg.serverConfig()
	if err != nil {
		return err
	}
	sc.Logger = log
	srv, err := a2a.New(ctx, c, feed, sc)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 2)
	go func() { errc <- srv.Run(ctx) }()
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
