package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Agent is anyone who talks to the board.
type Agent struct {
	AgentID      string  `json:"agent_id"`
	SessionLabel string  `json:"session_label"`
	RegisteredAt float64 `json:"registered_at"`
	LastSeen     float64 `json:"last_seen"`
}

// Job is a resource claim with a time-to-live.
type Job struct {
	Resource  string  `json:"resource"`
	AgentID   string  `json:"agent_id"`
	ClaimedAt float64 `json:"claimed_at"`
	ExpiresAt float64 `json:"expires_at"`
}

// Event is a single line in the audit trail.
type Event struct {
	ID       int64   `json:"id"`
	TS       float64 `json:"ts"`
	AgentID  string  `json:"agent_id"`
	Resource string  `json:"resource"`
	Kind     string  `json:"kind"`
	Detail   string  `json:"detail"`
}

// Store is the in-memory truth, persisted to JSON on disk.
type Store struct {
	mu     sync.RWMutex
	dbPath string
	dirty  bool

	Agents map[string]*Agent `json:"agents"`
	Jobs   map[string]*Job   `json:"jobs"`
	Events []Event           `json:"events"`
	nextID int64
}

const maxEvents = 500

func now() float64 {
	return float64(time.Now().UnixNano()) / 1e9
}

// storeState is only the serializable fields of Store.
type storeState struct {
	Agents map[string]*Agent `json:"agents"`
	Jobs   map[string]*Job   `json:"jobs"`
	Events []Event           `json:"events"`
	NextID int64             `json:"next_id"`
}

// NewStore creates the data dir, loads existing state, and initialises maps.
func NewStore(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	s := &Store{
		dbPath: dbPath,
		Agents: make(map[string]*Agent),
		Jobs:   make(map[string]*Job),
		Events: make([]Event, 0),
		nextID: 1,
	}

	if _, err := os.Stat(dbPath); err == nil {
		if err := s.LoadFromDisk(); err != nil {
			return nil, fmt.Errorf("load state: %w", err)
		}
	}

	return s, nil
}

// RegisterAgent records that an agent is alive.
func (s *Store) RegisterAgent(agentID, sessionLabel string) *Agent {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := now()
	if a, ok := s.Agents[agentID]; ok {
		a.LastSeen = t
		if sessionLabel != "" {
			a.SessionLabel = sessionLabel
		}
		s.logEvent(agentID, "", "register", "renewed session")
		s.dirty = true
		return a
	}

	a := &Agent{
		AgentID:      agentID,
		SessionLabel: sessionLabel,
		RegisteredAt: t,
		LastSeen:     t,
	}
	s.Agents[agentID] = a
	s.logEvent(agentID, "", "register", "new agent")
	s.dirty = true
	return a
}

// ClaimJob tries to take ownership of a resource.
// Returns (job, conflictHolder). If conflictHolder is non-nil, claim failed.
func (s *Store) ClaimJob(resource, agentID string, ttlSec float64) (*Job, *Job) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Auto-register the caller.
	if _, ok := s.Agents[agentID]; !ok {
		t := now()
		s.Agents[agentID] = &Agent{
			AgentID:      agentID,
			RegisteredAt: t,
			LastSeen:     t,
		}
		s.logEvent(agentID, "", "register", "auto-registered via claim")
	}

	now := now()
	if existing, ok := s.Jobs[resource]; ok && existing.ExpiresAt > now {
		if existing.AgentID == agentID {
			existing.ExpiresAt = now + ttlSec
			s.logEvent(agentID, resource, "claim", "renewed by same agent")
			s.dirty = true
			return existing, nil
		}
		s.logEvent(agentID, resource, "claim", "blocked by "+existing.AgentID)
		return nil, existing
	}

	job := &Job{
		Resource:  resource,
		AgentID:   agentID,
		ClaimedAt: now,
		ExpiresAt: now + ttlSec,
	}
	s.Jobs[resource] = job
	s.logEvent(agentID, resource, "claim", "claimed")
	s.dirty = true
	return job, nil
}

// Heartbeat extends a job. Only the current holder can do it.
func (s *Store) Heartbeat(resource, agentID string, ttlSec float64) (*Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, ok := s.Jobs[resource]
	if !ok || job.AgentID != agentID {
		return nil, false
	}

	now := now()
	job.ExpiresAt = now + ttlSec
	if a, ok := s.Agents[agentID]; ok {
		a.LastSeen = now
	}
	s.logEvent(agentID, resource, "heartbeat", "")
	s.dirty = true
	return job, true
}

// ReleaseJob drops a claim. Only the holder can release.
func (s *Store) ReleaseJob(resource, agentID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, ok := s.Jobs[resource]
	if !ok || job.AgentID != agentID {
		return false
	}

	delete(s.Jobs, resource)
	s.logEvent(agentID, resource, "release", "")
	s.dirty = true
	return true
}

// RemoveJob force-removes a job regardless of holder. Returns true if one existed.
func (s *Store) RemoveJob(resource string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, ok := s.Jobs[resource]
	if !ok {
		return false
	}
	delete(s.Jobs, resource)
	s.logEvent(job.AgentID, resource, "release", "forced")
	s.dirty = true
	return true
}

// ClearJobs removes all jobs. Returns the count removed.
func (s *Store) ClearJobs() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := len(s.Jobs)
	for res, job := range s.Jobs {
		s.logEvent(job.AgentID, res, "release", "cleared")
	}
	s.Jobs = make(map[string]*Job)
	s.dirty = true
	return n
}

// GetJob returns a job by resource, even if expired. Caller decides meaning.
func (s *Store) GetJob(resource string) *Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Jobs[resource]
}

// ListJobs returns jobs, optionally only active ones.
func (s *Store) ListJobs(activeOnly bool) []*Job {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := now()
	out := make([]*Job, 0, len(s.Jobs))
	for _, j := range s.Jobs {
		if activeOnly && j.ExpiresAt <= now {
			continue
		}
		// Return a shallow copy to avoid callers mutating stored state.
		out = append(out, &Job{
			Resource:  j.Resource,
			AgentID:   j.AgentID,
			ClaimedAt: j.ClaimedAt,
			ExpiresAt: j.ExpiresAt,
		})
	}
	return out
}

// ListAgents returns all known agents.
func (s *Store) ListAgents() []*Agent {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*Agent, 0, len(s.Agents))
	for _, a := range s.Agents {
		out = append(out, &Agent{
			AgentID:      a.AgentID,
			SessionLabel: a.SessionLabel,
			RegisteredAt: a.RegisteredAt,
			LastSeen:     a.LastSeen,
		})
	}
	return out
}

// ListEvents returns recent events, newest first.
func (s *Store) ListEvents(limit int) []Event {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if limit <= 0 || limit > len(s.Events) {
		limit = len(s.Events)
	}
	out := make([]Event, limit)
	for i := 0; i < limit; i++ {
		out[i] = s.Events[len(s.Events)-1-i]
	}
	return out
}

// ExpireJobs removes stale claims and returns what was removed.
func (s *Store) ExpireJobs() []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := now()
	var expired []*Job
	for res, job := range s.Jobs {
		if job.ExpiresAt <= now {
			expired = append(expired, job)
			delete(s.Jobs, res)
			s.logEvent(job.AgentID, res, "expire", "ttl expired")
			s.dirty = true
		}
	}
	return expired
}

func (s *Store) logEvent(agentID, resource, kind, detail string) {
	e := Event{
		ID:       s.nextID,
		TS:       now(),
		AgentID:  agentID,
		Resource: resource,
		Kind:     kind,
		Detail:   detail,
	}
	s.nextID++
	s.Events = append(s.Events, e)
	if len(s.Events) > maxEvents {
		s.Events = s.Events[len(s.Events)-maxEvents:]
	}
}

// Persist writes state to disk atomically.
func (s *Store) Persist() error {
	s.mu.RLock()
	state := storeState{
		Agents: s.Agents,
		Jobs:   s.Jobs,
		Events: s.Events,
		NextID: s.nextID,
	}
	wasDirty := s.dirty
	s.mu.RUnlock()

	if !wasDirty {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(s.dbPath), 0o755); err != nil {
		return err
	}

	tmp := s.dbPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}

	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(state); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmp, s.dbPath); err != nil {
		return err
	}

	s.mu.Lock()
	s.dirty = false
	s.mu.Unlock()
	return nil
}

// LoadFromDisk reads state from disk.
func (s *Store) LoadFromDisk() error {
	data, err := os.ReadFile(s.dbPath)
	if err != nil {
		return err
	}

	var state storeState
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if state.Agents != nil {
		s.Agents = state.Agents
	} else {
		s.Agents = make(map[string]*Agent)
	}
	if state.Jobs != nil {
		s.Jobs = state.Jobs
	} else {
		s.Jobs = make(map[string]*Job)
	}
	if state.Events != nil {
		s.Events = state.Events
	} else {
		s.Events = make([]Event, 0)
	}
	s.nextID = state.NextID
	if s.nextID == 0 {
		s.nextID = 1
	}
	return nil
}

// StartPersistLoop writes dirty state to disk periodically.
func (s *Store) StartPersistLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = s.Persist()
		case <-ctx.Done():
			_ = s.Persist()
			return
		}
	}
}

// PruneAgents removes agents whose last_seen is older than maxAge seconds.
// Returns the list of pruned agent IDs. Must be called under the write lock.
func (s *Store) PruneAgents(maxAge float64) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	cutoff := now() - maxAge
	var pruned []string
	for id, a := range s.Agents {
		if a.LastSeen < cutoff {
			pruned = append(pruned, id)
			delete(s.Agents, id)
			idle := now() - a.LastSeen
			s.logEvent(id, "", "prune", fmt.Sprintf("idle %.0fs", idle))
			s.dirty = true
		}
	}
	return pruned
}

// StartExpiryLoop removes dead claims and stale agents, then persists when changes happen.
func (s *Store) StartExpiryLoop(ctx context.Context, interval time.Duration, maxAgentAge float64) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			expired := s.ExpireJobs()
			pruned := s.PruneAgents(maxAgentAge)
			if len(expired) > 0 || len(pruned) > 0 {
				_ = s.Persist()
			}
		case <-ctx.Done():
			return
		}
	}
}
