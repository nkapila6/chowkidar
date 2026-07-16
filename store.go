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
	Project   string  `json:"project"`
	Resource  string  `json:"resource"`
	AgentID   string  `json:"agent_id"`
	ClaimedAt float64 `json:"claimed_at"`
	ExpiresAt float64 `json:"expires_at"`
}

// DoneTask records a completed resource claim.
type DoneTask struct {
	Project     string  `json:"project"`
	Resource    string  `json:"resource"`
	AgentID     string  `json:"agent_id"`
	FinishedAt  float64 `json:"finished_at"`
	DurationSec float64 `json:"duration_sec"`
	Note        string  `json:"note"`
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
	Done   []DoneTask        `json:"done"`
	Events []Event           `json:"events"`
	nextID int64
}

const maxEvents = 500
const maxDone = 1000

func now() float64 {
	return float64(time.Now().UnixNano()) / 1e9
}

// storeState is only the serializable fields of Store.
type storeState struct {
	Agents map[string]*Agent `json:"agents"`
	Jobs   map[string]*Job   `json:"jobs"`
	Done   []DoneTask        `json:"done"`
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
		Done:   make([]DoneTask, 0),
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

func jobKey(project, resource string) string {
	return project + "/" + resource
}

// ClaimJob tries to take ownership of a resource in a project.
// Returns (job, conflictHolder). If conflictHolder is non-nil, claim failed.
func (s *Store) ClaimJob(project, resource, agentID string, ttlSec float64) (*Job, *Job) {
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

	key := jobKey(project, resource)
	now := now()
	if existing, ok := s.Jobs[key]; ok && existing.ExpiresAt > now {
		if existing.AgentID == agentID {
			existing.ExpiresAt = now + ttlSec
			s.logEvent(agentID, project+"/"+resource, "claim", "renewed by same agent")
			s.dirty = true
			return existing, nil
		}
		s.logEvent(agentID, project+"/"+resource, "claim", "blocked by "+existing.AgentID)
		return nil, existing
	}

	job := &Job{
		Project:   project,
		Resource:  resource,
		AgentID:   agentID,
		ClaimedAt: now,
		ExpiresAt: now + ttlSec,
	}
	s.Jobs[key] = job
	s.logEvent(agentID, project+"/"+resource, "claim", "claimed")
	s.dirty = true
	return job, nil
}

// Heartbeat extends a job. Only the current holder can do it.
func (s *Store) Heartbeat(project, resource, agentID string, ttlSec float64) (*Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := jobKey(project, resource)
	job, ok := s.Jobs[key]
	if !ok || job.AgentID != agentID {
		return nil, false
	}

	now := now()
	job.ExpiresAt = now + ttlSec
	if a, ok := s.Agents[agentID]; ok {
		a.LastSeen = now
	}
	s.logEvent(agentID, project+"/"+resource, "heartbeat", "")
	s.dirty = true
	return job, true
}

// ReleaseJob drops a claim. Only the holder can release.
func (s *Store) ReleaseJob(project, resource, agentID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := jobKey(project, resource)
	job, ok := s.Jobs[key]
	if !ok || job.AgentID != agentID {
		return false
	}

	delete(s.Jobs, key)
	s.logEvent(agentID, project+"/"+resource, "release", "")
	s.dirty = true
	return true
}

// RemoveJob force-removes a job regardless of holder. Returns true if one existed.
func (s *Store) RemoveJob(project, resource string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := jobKey(project, resource)
	job, ok := s.Jobs[key]
	if !ok {
		return false
	}
	delete(s.Jobs, key)
	s.logEvent(job.AgentID, project+"/"+resource, "release", "forced")
	s.dirty = true
	return true
}

// ClearJobs removes jobs. If project is empty, all jobs; otherwise only that project.
// Returns the count removed.
func (s *Store) ClearJobs(project string) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	var keys []string
	for key, job := range s.Jobs {
		if project == "" || job.Project == project {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		job := s.Jobs[key]
		delete(s.Jobs, key)
		s.logEvent(job.AgentID, job.Project+"/"+job.Resource, "release", "cleared")
	}
	s.dirty = true
	return len(keys)
}

// GetJob returns a job by project and resource, even if expired. Caller decides meaning.
func (s *Store) GetJob(project, resource string) *Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Jobs[jobKey(project, resource)]
}

// ListJobs returns jobs, optionally only active ones, optionally filtered by project.
func (s *Store) ListJobs(project string, activeOnly bool) []*Job {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := now()
	out := make([]*Job, 0, len(s.Jobs))
	for _, j := range s.Jobs {
		if project != "" && j.Project != project {
			continue
		}
		if activeOnly && j.ExpiresAt <= now {
			continue
		}
		// Return a shallow copy to avoid callers mutating stored state.
		out = append(out, &Job{
			Project:   j.Project,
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
	for key, job := range s.Jobs {
		if job.ExpiresAt <= now {
			expired = append(expired, job)
			delete(s.Jobs, key)
			s.logEvent(job.AgentID, job.Project+"/"+job.Resource, "expire", "ttl expired")
			s.dirty = true
		}
	}
	return expired
}

// MarkDone records a completed task. If the agent holds the job, it is released.
func (s *Store) MarkDone(project, resource, agentID, note string) (*DoneTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := now()
	key := jobKey(project, resource)
	var duration float64
	held := false
	if job, ok := s.Jobs[key]; ok {
		duration = t - job.ClaimedAt
		if job.AgentID == agentID {
			delete(s.Jobs, key)
			s.logEvent(agentID, project+"/"+resource, "release", "done")
			held = true
		} else {
			s.logEvent(agentID, project+"/"+resource, "done", "note: "+note)
		}
	} else {
		s.logEvent(agentID, project+"/"+resource, "done", "note: "+note)
	}
	if duration < 0 {
		duration = 0
	}

	done := &DoneTask{
		Project:     project,
		Resource:    resource,
		AgentID:     agentID,
		FinishedAt:  t,
		DurationSec: duration,
		Note:        note,
	}
	s.Done = append(s.Done, *done)
	if len(s.Done) > maxDone {
		s.Done = s.Done[len(s.Done)-maxDone:]
	}
	s.dirty = true
	return done, held
}

// ListDone returns recent done tasks, newest first. Empty project means all.
func (s *Store) ListDone(project string, limit int) []DoneTask {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]DoneTask, 0, limit)
	for i := len(s.Done) - 1; i >= 0; i-- {
		if project != "" && s.Done[i].Project != project {
			continue
		}
		out = append(out, s.Done[i])
		if len(out) >= limit && limit > 0 {
			break
		}
	}
	return out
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
		Done:   s.Done,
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
	if state.Done != nil {
		s.Done = state.Done
	} else {
		s.Done = make([]DoneTask, 0)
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
