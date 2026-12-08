package web

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"

	"behalf/bridge/internal/webpush"
)

const maxBody = 4096

type notifyView struct {
	Title        string
	Refresh      int
	Target       string
	GnotifServer string
	GnotifNet    string
	VAPID        string
}

func (s *Server) notify(w http.ResponseWriter, r *http.Request) {
	s.securityHeaders(w, s.notifCSP)
	v := notifyView{Title: "Notifications", Target: s.cfg.Escrow, GnotifServer: s.cfg.Gnotif.Server, GnotifNet: s.cfg.Gnotif.Network}
	if s.store != nil {
		v.VAPID = s.cfg.Push.VAPID.PublicKey()
	}
	s.render(w, "notify", http.StatusOK, v)
}

// sameOrigin refuses state changes a page of another origin could send:
// the browser's Origin (or Sec-Fetch-Site) must name this bridge, and the
// body must be JSON, which a cross-origin form cannot send without a
// preflight.
func (s *Server) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o := r.Header.Get("Origin")
		switch {
		case o != "":
			if o != s.origin {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		case r.Header.Get("Sec-Fetch-Site") != "same-origin":
			http.Error(w, "missing Origin", http.StatusForbidden)
			return
		}
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			http.Error(w, "want application/json", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r)
	})
}

type subscribeReq struct {
	Address      string               `json:"address"`
	Subscription webpush.Subscription `json:"subscription"`
}

func (s *Server) subscribe(w http.ResponseWriter, r *http.Request) {
	var req subscribeReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	if _, err := crypto.AddressFromBech32(req.Address); err != nil {
		http.Error(w, "address: not a gno.land address", http.StatusBadRequest)
		return
	}
	if err := s.checkEndpoint(req.Subscription.Endpoint); err != nil {
		http.Error(w, "endpoint: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := req.Subscription.Keys.Check(); err != nil {
		http.Error(w, "keys: "+err.Error(), http.StatusBadRequest)
		return
	}
	vctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := s.sender.Send(vctx, req.Subscription, verifyPush); err != nil {
		http.Error(w, "the push service refused a test notification to this subscription", http.StatusBadRequest)
		return
	}
	now := s.cfg.Now().UTC()
	err := s.store.put(record{Address: req.Address, Sub: req.Subscription, Created: now, Expires: now.Add(s.cfg.Push.TTL)}, now)
	switch {
	case errors.Is(err, errFull):
		http.Error(w, err.Error(), http.StatusTooManyRequests)
	case err != nil:
		s.cfg.Logger.Error("push store", "err", err)
		http.Error(w, "store failed", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) unsubscribe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Endpoint == "" {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	if _, err := s.store.remove(req.Endpoint); err != nil {
		s.cfg.Logger.Error("push store", "err", err)
		http.Error(w, "store failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkEndpoint keeps pushes to known push services: the bridge POSTs to
// every stored endpoint, so any other host would make it an open relay.
func (s *Server) checkEndpoint(raw string) error {
	if len(raw) > 1024 {
		return errors.New("too long")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("not an absolute URL")
	}
	p := s.cfg.Push
	if p.AllowInsecureEndpoints {
		if u.Scheme != "https" && u.Scheme != "http" {
			return errors.New("not http(s)")
		}
		return nil
	}
	if u.Scheme != "https" || u.Port() != "" {
		return errors.New("must be https on the default port")
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range p.EndpointHosts {
		if suffix, ok := strings.CutPrefix(h, "*."); ok {
			if strings.HasSuffix(host, "."+suffix) {
				return nil
			}
		} else if host == h {
			return nil
		}
	}
	return errors.New("not a known push service")
}

// limited applies the per-IP rate limit.
func (s *Server) limited(next http.Handler) http.Handler { return s.limitedBy(s.limiter, next) }

// limitedBy applies the per-IP rate limit of l.
func (s *Server) limitedBy(l *limiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, wait := l.allow(s.clientIP(r), s.cfg.Now()); !ok {
			w.Header().Set("Retry-After", retryAfter(wait))
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustForwardedFor {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(ip) != nil {
				return limitKey(ip)
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return limitKey(host)
}

// limitKey buckets IPv6 clients by /64, the block one host usually holds.
func limitKey(ip string) string {
	p := net.ParseIP(ip)
	if p == nil || p.To4() != nil {
		return ip
	}
	return p.Mask(net.CIDRMask(64, 128)).String() + "/64"
}
