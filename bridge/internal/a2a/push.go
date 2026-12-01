package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"
)

const (
	pushQueue     = 256 // per worker; a full queue drops the notification
	maxRedirects  = 3
	tokenHeader   = "A2A-Notification-Token"
	pushUserAgent = "behalfd-push"
)

var errBlockedTarget = errors.New("push target address not allowed")

// cgnat is RFC 6598 shared address space, not covered by net.IP.IsPrivate.
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func blockedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || cgnat.Contains(ip)
}

// asyncPush delivers push notifications off the caller's goroutine: a slow
// or dead webhook never delays an execution or the poller. Notifications of
// one task go through one worker, so they stay in order. It ignores proxy
// environment variables and, unless allowPrivate, refuses to dial loopback,
// private, link-local, CGNAT, unspecified or multicast addresses.
type asyncPush struct {
	client  *http.Client
	timeout time.Duration
	queues  []chan pushJob
	log     *slog.Logger
}

type pushJob struct {
	cfg *sdk.PushConfig
	ev  sdk.Event
}

var _ push.Sender = (*asyncPush)(nil)

func newAsyncPush(ctx context.Context, workers int, timeout time.Duration, allowPrivate bool, log *slog.Logger) *asyncPush {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	if !allowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || blockedIP(ip) {
				return fmt.Errorf("%w: %s", errBlockedTarget, host)
			}
			return nil
		}
	}
	p := &asyncPush{
		client: &http.Client{
			Transport: &http.Transport{Proxy: nil, DialContext: dialer.DialContext, MaxIdleConns: 32, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: timeout},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return fmt.Errorf("stopped after %d redirects", maxRedirects)
				}
				if req.URL.Host != via[len(via)-1].URL.Host {
					req.Header.Del(tokenHeader)
				}
				return nil
			},
		},
		timeout: timeout,
		log:     log,
	}
	for range workers {
		q := make(chan pushJob, pushQueue)
		p.queues = append(p.queues, q)
		go p.work(ctx, q)
	}
	return p
}

// SendPush queues the notification and returns at once.
func (p *asyncPush) SendPush(_ context.Context, cfg *sdk.PushConfig, ev sdk.Event) error {
	h := fnv.New32a()
	h.Write([]byte(ev.TaskInfo().TaskID))
	select {
	case p.queues[h.Sum32()%uint32(len(p.queues))] <- pushJob{cfg, ev}:
	default:
		p.log.Warn("push queue full; notification dropped", "task", ev.TaskInfo().TaskID, "url", cfg.URL)
	}
	return nil
}

func (p *asyncPush) work(ctx context.Context, q chan pushJob) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-q:
			if err := p.send(ctx, j); err != nil {
				p.log.Warn("push", "task", j.ev.TaskInfo().TaskID, "url", j.cfg.URL, "err", err)
			}
		}
	}
}

func (p *asyncPush) send(ctx context.Context, j pushJob) error {
	body, err := json.Marshal(sdk.StreamResponse{Event: j.ev})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", pushUserAgent)
	if j.cfg.Token != "" {
		req.Header.Set(tokenHeader, j.cfg.Token)
	}
	if a := j.cfg.Auth; a != nil && a.Credentials != "" {
		switch strings.ToLower(a.Scheme) {
		case "bearer":
			req.Header.Set("Authorization", "Bearer "+a.Credentials)
		case "basic":
			req.Header.Set("Authorization", "Basic "+a.Credentials)
		}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook answered %s", resp.Status)
	}
	return nil
}
