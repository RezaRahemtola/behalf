package a2a

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/gob"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"
)

// cacheStore is a taskstore.Store with the semantics of a2a-go's InMemory
// store (owner per task, versions, List order and paging) that can forget
// tasks. Forgetting is safe because the chain is the source of truth: a read
// of a forgotten task re-imports it; only ListTasks no longer shows it.
type cacheStore struct {
	mu    sync.RWMutex
	tasks map[sdk.TaskID]*cached
	user  taskstore.Authenticator
	now   func() time.Time
}

type cached struct {
	task    *sdk.Task
	version taskstore.TaskVersion
	user    string
	updated time.Time
}

var _ taskstore.Store = (*cacheStore)(nil)

func newCacheStore(user taskstore.Authenticator) *cacheStore {
	return &cacheStore{tasks: map[sdk.TaskID]*cached{}, user: user, now: time.Now}
}

func deepCopy[T any](v *T) (*T, error) {
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(*v); err != nil {
		return nil, err
	}
	var out T
	if err := gob.NewDecoder(&buf).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *cacheStore) Create(ctx context.Context, task *sdk.Task) (taskstore.TaskVersion, error) {
	if err := validateTask(task); err != nil {
		return taskstore.TaskVersionMissing, err
	}
	u, err := s.user(ctx)
	if err != nil {
		return taskstore.TaskVersionMissing, fmt.Errorf("taskstore auth failed: %w", err)
	}
	cp, err := deepCopy(task)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks[task.ID] != nil {
		return taskstore.TaskVersionMissing, taskstore.ErrTaskAlreadyExists
	}
	s.tasks[task.ID] = &cached{task: cp, version: 1, user: u, updated: s.now()}
	return 1, nil
}

func (s *cacheStore) Update(ctx context.Context, req *taskstore.UpdateRequest) (taskstore.TaskVersion, error) {
	if err := validateTask(req.Task); err != nil {
		return taskstore.TaskVersionMissing, err
	}
	u, err := s.user(ctx)
	if err != nil {
		return taskstore.TaskVersionMissing, fmt.Errorf("taskstore auth failed: %w", err)
	}
	cp, err := deepCopy(req.Task)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.tasks[req.Task.ID]
	if st == nil || st.user != u {
		return taskstore.TaskVersionMissing, sdk.ErrTaskNotFound
	}
	if req.PrevVersion != taskstore.TaskVersionMissing && st.version != req.PrevVersion {
		return taskstore.TaskVersionMissing, taskstore.ErrConcurrentModification
	}
	v := st.version + 1
	s.tasks[req.Task.ID] = &cached{task: cp, version: v, user: st.user, updated: s.now()}
	return v, nil
}

func (s *cacheStore) Get(ctx context.Context, id sdk.TaskID) (*taskstore.StoredTask, error) {
	s.mu.RLock()
	st, ok := s.tasks[id]
	s.mu.RUnlock()
	if !ok {
		return nil, sdk.ErrTaskNotFound
	}
	u, err := s.user(ctx)
	if err != nil {
		return nil, fmt.Errorf("taskstore auth failed: %w", err)
	}
	if st.user != u {
		return nil, sdk.ErrTaskNotFound
	}
	t, err := deepCopy(st.task)
	if err != nil {
		return nil, err
	}
	return &taskstore.StoredTask{Task: t, Version: st.version, User: st.user}, nil
}

func (s *cacheStore) List(ctx context.Context, req *sdk.ListTasksRequest) (*sdk.ListTasksResponse, error) {
	u, err := s.user(ctx)
	if u == "" || err != nil {
		return nil, sdk.ErrUnauthenticated
	}
	size := req.PageSize
	switch {
	case size == 0:
		size = 50
	case size < 1 || size > 100:
		return nil, fmt.Errorf("page size must be between 1 and 100 inclusive, got %d: %w", size, sdk.ErrInvalidRequest)
	}
	s.mu.RLock()
	var match []*cached
	for _, st := range s.tasks {
		t := st.task
		if st.user != u ||
			req.ContextID != "" && t.ContextID != req.ContextID ||
			req.Status != sdk.TaskStateUnspecified && t.Status.State != req.Status ||
			req.StatusTimestampAfter != nil && t.Status.Timestamp != nil && t.Status.Timestamp.Before(*req.StatusTimestampAfter) {
			continue
		}
		match = append(match, st)
	}
	s.mu.RUnlock()
	total := len(match)
	slices.SortFunc(match, func(a, b *cached) int {
		if c := b.updated.Compare(a.updated); c != 0 {
			return c
		}
		return strings.Compare(string(b.task.ID), string(a.task.ID))
	})
	if req.PageToken != "" {
		at, id, err := decodePageToken(req.PageToken)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(match, func(c *cached) bool {
			if cmp := c.updated.Compare(at); cmp != 0 {
				return cmp < 0
			}
			return string(c.task.ID) < string(id)
		})
		if i < 0 {
			i = len(match)
		}
		match = match[i:]
	}
	next := ""
	if size < len(match) {
		last := match[size-1]
		next = encodePageToken(last.updated, last.task.ID)
		match = match[:size]
	} else {
		size = len(match)
	}
	hist := 100
	if req.HistoryLength != nil {
		hist = *req.HistoryLength
	}
	var tasks []*sdk.Task
	for _, st := range match {
		t, err := deepCopy(st.task)
		if err != nil {
			return nil, err
		}
		if hist <= 0 {
			t.History = []*sdk.Message{}
		} else if len(t.History) > hist {
			t.History = t.History[len(t.History)-hist:]
		}
		if !req.IncludeArtifacts {
			t.Artifacts = nil
		}
		tasks = append(tasks, t)
	}
	return &sdk.ListTasksResponse{Tasks: tasks, TotalSize: total, PageSize: size, NextPageToken: next}, nil
}

func encodePageToken(at time.Time, id sdk.TaskID) string {
	return base64.URLEncoding.EncodeToString(fmt.Appendf(nil, "%s_%s", at.Format(time.RFC3339Nano), id))
}

func decodePageToken(tok string) (time.Time, sdk.TaskID, error) {
	raw, err := base64.URLEncoding.DecodeString(tok)
	if err != nil {
		return time.Time{}, "", sdk.ErrParseError
	}
	// RFC 3339 times hold no '_'; task ids may.
	ts, id, ok := strings.Cut(string(raw), "_")
	if !ok {
		return time.Time{}, "", sdk.ErrParseError
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, "", sdk.ErrParseError
	}
	return at, sdk.TaskID(id), nil
}

// prune forgets terminal tasks not updated for ttl, then the least recently
// updated tasks beyond max (terminal ones first), skipping ids keep reports
// true for. It returns the forgotten ids.
func (s *cacheStore) prune(ttl time.Duration, max int, keep func(sdk.TaskID) bool) []sdk.TaskID {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []sdk.TaskID
	var rest []*cached
	for id, st := range s.tasks {
		if keep(id) {
			continue
		}
		if ttl > 0 && st.task.Status.State.Terminal() && now.Sub(st.updated) > ttl {
			delete(s.tasks, id)
			out = append(out, id)
			continue
		}
		rest = append(rest, st)
	}
	if max <= 0 || len(s.tasks) <= max {
		return out
	}
	slices.SortFunc(rest, func(a, b *cached) int {
		at, bt := a.task.Status.State.Terminal(), b.task.Status.State.Terminal()
		if at != bt {
			if at {
				return -1
			}
			return 1
		}
		return a.updated.Compare(b.updated)
	})
	for _, st := range rest {
		if len(s.tasks) <= max {
			break
		}
		delete(s.tasks, st.task.ID)
		out = append(out, st.task.ID)
	}
	return out
}

func (s *cacheStore) count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.tasks)
}

// forgetPushes drops the push configs of forgotten tasks.
func forgetPushes(ctx context.Context, p push.ConfigStore, ids []sdk.TaskID) {
	for _, id := range ids {
		p.DeleteAll(ctx, id)
	}
}

// validateTask mirrors a2a-go's store check: metadata holds JSON values only.
func validateTask(t *sdk.Task) error {
	if t == nil {
		return nil
	}
	msgs := append([]*sdk.Message{t.Status.Message}, t.History...)
	for _, m := range msgs {
		if m == nil {
			continue
		}
		if err := validateParts(m.Parts, m.Metadata); err != nil {
			return err
		}
	}
	for _, a := range t.Artifacts {
		if a == nil {
			continue
		}
		if err := validateParts(a.Parts, a.Metadata); err != nil {
			return err
		}
	}
	return validateMeta(t.Metadata, map[string]struct{}{})
}

func validateParts(parts sdk.ContentParts, meta map[string]any) error {
	for _, p := range parts {
		if err := validateMeta(p.Meta(), map[string]struct{}{}); err != nil {
			return err
		}
	}
	return validateMeta(meta, map[string]struct{}{})
}

func validateMeta(v any, seen map[string]struct{}) error {
	switch v := v.(type) {
	case nil, bool, int, int8, int16, int32, int64, float32, float64, string:
		return nil
	case map[string]any:
		if v == nil {
			return nil
		}
		return validateNested(fmt.Sprintf("%p", v), seen, func(yield func(any) error) error {
			for _, e := range v {
				if err := yield(e); err != nil {
					return err
				}
			}
			return nil
		})
	case []any:
		if v == nil {
			return nil
		}
		return validateNested(fmt.Sprintf("%p", v), seen, func(yield func(any) error) error {
			for _, e := range v {
				if err := yield(e); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return fmt.Errorf("%T is not permitted in Metadata, must be one of nil, bool, int, float, string, []any, map[string]any", v)
}

func validateNested(key string, seen map[string]struct{}, each func(func(any) error) error) error {
	if _, ok := seen[key]; ok {
		return fmt.Errorf("circular reference in Metadata")
	}
	seen[key] = struct{}{}
	defer delete(seen, key)
	return each(func(e any) error { return validateMeta(e, seen) })
}
