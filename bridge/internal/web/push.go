package web

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"net/http"
	"net/url"
	"time"

	"behalf/bridge/internal/events"
	"behalf/bridge/internal/webpush"
)

// notification is the push payload; Link is also the notification tag in
// bp-sw.js, equal to the link gnotif renders for the same event so the two
// channels replace each other's notification instead of stacking.
type notification struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Link  string `json:"link"`
}

// Mirrors r/behalf's gnotif trigger (notify.gno): title, body template and
// link /a/{grant}/{task} with each value escaped as one path segment.
func approvalNotification(attrs map[string]string) notification {
	n := notification{
		Title: "Approval needed",
		Body:  attrs["amount"] + " ugnot to " + attrs["payee"] + " (grant " + attrs["grant"] + ")",
		Link:  "/a/" + url.PathEscape(attrs["grant"]) + "/" + url.PathEscape(attrs["task"]),
	}
	if len(n.Body) > 255 {
		n.Body = n.Body[:255]
	}
	return n
}

type pushJob struct {
	rec     record
	payload []byte
}

const queueSize = 256

// pushLoop resubscribes a failed feed with capped backoff until ctx ends.
func (s *Server) pushLoop(ctx context.Context) error {
	workers := make([]chan pushJob, s.cfg.Push.Workers)
	for i := range workers {
		workers[i] = make(chan pushJob, queueSize)
		go s.pushWorker(ctx, workers[i])
	}
	delay := time.Second
	for {
		ch, err := s.feed.Subscribe(ctx, s.cfg.Escrow, []string{"ApprovalRequested"})
		if err == nil {
			delay = time.Second
			for ev := range ch {
				s.dispatch(ev, workers)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.cfg.Logger.Warn("backup push feed down", "err", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, time.Minute)
	}
}

func (s *Server) dispatch(ev events.Event, workers []chan pushJob) {
	if ev.Attrs["task"] == "" || ev.Attrs["grant"] == "" {
		return
	}
	payload, _ := json.Marshal(approvalNotification(ev.Attrs))
	addrs := []string{ev.Attrs["owner"]}
	if a := ev.Attrs["approver"]; a != "" && a != addrs[0] {
		addrs = append(addrs, a)
	}
	for _, rec := range s.store.forAddresses(s.cfg.Now(), addrs...) {
		// One endpoint always goes to the same worker, keeping its order.
		h := fnv.New32a()
		h.Write([]byte(rec.Sub.Endpoint))
		select {
		case workers[h.Sum32()%uint32(len(workers))] <- pushJob{rec: rec, payload: payload}:
		default:
			s.cfg.Logger.Warn("backup push dropped: queue full", "task", ev.Attrs["task"])
		}
	}
}

func (s *Server) pushWorker(ctx context.Context, jobs <-chan pushJob) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-jobs:
			s.deliver(ctx, j)
		}
	}
}

// deliver tries a push up to 3 times; a subscription the push service no
// longer knows or refuses (bad key, wrong VAPID key) is deleted.
func (s *Server) deliver(ctx context.Context, j pushJob) {
	backoff := time.Second
	for attempt := 1; ; attempt++ {
		err := s.sender.Send(ctx, j.rec.Sub, j.payload)
		if err == nil {
			return
		}
		var se *webpush.StatusError
		if errors.As(err, &se) && (se.Gone() || se.Code == http.StatusBadRequest || se.Code == http.StatusForbidden) {
			if _, err := s.store.removeIf(j.rec.Sub.Endpoint, j.rec.Address); err != nil {
				s.cfg.Logger.Error("push store", "err", err)
			}
			return
		}
		if attempt == 3 || (se != nil && !se.Temporary()) || ctx.Err() != nil {
			s.cfg.Logger.Warn("backup push failed", "address", j.rec.Address, "attempts", attempt, "err", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 4
	}
}

// verifyPush is sent before a subscription is stored: only an endpoint
// whose push service accepts a message encrypted to its keys is kept.
var verifyPush = []byte(`{"title":"Backup notifications are on","body":"Behalf will notify this device about approval requests.","link":"/notify"}`)
