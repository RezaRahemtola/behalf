package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"behalf/bridge/internal/webpush"
)

// record is one backup push subscription: one address per endpoint. It
// lapses at Expires unless the browser subscribes again.
type record struct {
	Address string               `json:"address"`
	Sub     webpush.Subscription `json:"subscription"`
	Created time.Time            `json:"created"`
	Expires time.Time            `json:"expires"`
}

var errFull = errors.New("too many subscriptions")

// store keeps subscriptions by endpoint, written to a JSON file (when set)
// on every change.
type store struct {
	path          string
	max, perAddr  int
	mu            sync.Mutex
	byEndpoint    map[string]record
	addressCounts map[string]int
}

func openStore(path string, max, perAddr int) (*store, error) {
	s := &store{path: path, max: max, perAddr: perAddr, byEndpoint: map[string]record{}, addressCounts: map[string]int{}}
	if path == "" {
		return s, nil
	}
	bz, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []record
	if err := json.Unmarshal(bz, &recs); err != nil {
		return nil, fmt.Errorf("push store %s: %w", path, err)
	}
	for _, r := range recs {
		s.add(r)
	}
	return s, nil
}

func (s *store) add(r record) {
	if old, ok := s.byEndpoint[r.Sub.Endpoint]; ok {
		s.dec(old.Address)
	}
	s.byEndpoint[r.Sub.Endpoint] = r
	s.addressCounts[r.Address]++
}

func (s *store) dec(addr string) {
	if s.addressCounts[addr]--; s.addressCounts[addr] <= 0 {
		delete(s.addressCounts, addr)
	}
}

// prune drops records expired at now; it reports whether any was dropped.
func (s *store) prune(now time.Time) bool {
	dropped := false
	for ep, r := range s.byEndpoint {
		if !now.Before(r.Expires) {
			delete(s.byEndpoint, ep)
			s.dec(r.Address)
			dropped = true
		}
	}
	return dropped
}

// put adds r or replaces the record of its endpoint. A full address or
// store refuses new endpoints rather than evicting: an eviction would let
// anyone silence someone else's subscription.
func (s *store) put(r record, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prune(now) {
		if err := s.save(); err != nil {
			return err
		}
	}
	old, replacing := s.byEndpoint[r.Sub.Endpoint]
	if !replacing && len(s.byEndpoint) >= s.max {
		return errFull
	}
	if (!replacing || old.Address != r.Address) && s.addressCounts[r.Address] >= s.perAddr {
		return fmt.Errorf("%w for this address", errFull)
	}
	s.add(r)
	if err := s.save(); err != nil {
		if replacing {
			s.add(old)
		} else {
			delete(s.byEndpoint, r.Sub.Endpoint)
			s.dec(r.Address)
		}
		return err
	}
	return nil
}

// remove drops the endpoint's record.
func (s *store) remove(endpoint string) (bool, error) { return s.removeIf(endpoint, "") }

// removeIf drops the endpoint's record if it (still) belongs to addr, or to
// anyone when addr is empty.
func (s *store) removeIf(endpoint, addr string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.byEndpoint[endpoint]
	if !ok || (addr != "" && r.Address != addr) {
		return false, nil
	}
	delete(s.byEndpoint, endpoint)
	s.dec(r.Address)
	return true, s.save()
}

// forAddresses returns the unexpired records of any of addrs.
func (s *store) forAddresses(now time.Time, addrs ...string) []record {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []record
	for _, r := range s.byEndpoint {
		if !now.Before(r.Expires) {
			continue
		}
		for _, a := range addrs {
			if r.Address == a {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

func (s *store) save() error {
	if s.path == "" {
		return nil
	}
	recs := make([]record, 0, len(s.byEndpoint))
	for _, r := range s.byEndpoint {
		recs = append(recs, r)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Sub.Endpoint < recs[j].Sub.Endpoint })
	bz, err := json.MarshalIndent(recs, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".push-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bz); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}
