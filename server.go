package chowkidar

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const version = "0.3.0"

// ServerConfig holds runtime settings.
type ServerConfig struct {
	Host     string
	Port     int
	DBPath   string
	PidFile  string
	StaleSec float64
}

// Server wraps the HTTP router and the store.
type Server struct {
	store  *Store
	config ServerConfig
}

// NewServer builds a server with routes.
func NewServer(store *Store, cfg ServerConfig) *Server {
	return &Server{store: store, config: cfg}
}

func (srv *Server) router() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", srv.handleDashboard)
	mux.HandleFunc("GET /api/health", srv.handleHealth)
	mux.HandleFunc("POST /api/agents/register", srv.handleRegister)
	mux.HandleFunc("POST /api/jobs/claim", srv.handleClaim)
	mux.HandleFunc("POST /api/jobs/touch", srv.handleTouch)
	mux.HandleFunc("POST /api/jobs/release", srv.handleRelease)
	mux.HandleFunc("GET /api/jobs", srv.handleListJobs)
	mux.HandleFunc("GET /api/jobs/lookup", srv.handleGetJob)
	mux.HandleFunc("DELETE /api/jobs/lookup", srv.handleRemoveJob)
	mux.HandleFunc("GET /api/agents", srv.handleListAgents)
	mux.HandleFunc("GET /api/events", srv.handleListEvents)
	mux.HandleFunc("POST /api/jobs/clear", srv.handleClearJobs)
	mux.HandleFunc("POST /api/agents/prune", srv.handlePruneAgents)
	mux.HandleFunc("POST /api/jobs/done", srv.handleDone)
	mux.HandleFunc("GET /api/done", srv.handleListDone)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (srv *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(renderDashboard(srv.store, srv.config.StaleSec)))
}

func (srv *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version})
}

func (srv *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AgentID      string `json:"agent_id"`
		SessionLabel string `json:"session_label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if body.AgentID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "agent_id required"})
		return
	}

	a := srv.store.RegisterAgent(body.AgentID, body.SessionLabel)
	_ = srv.store.Persist()
	writeJSON(w, http.StatusOK, a)
}

func (srv *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project  string `json:"project"`
		Resource string `json:"resource"`
		AgentID  string `json:"agent_id"`
		PID      int    `json:"pid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if body.Resource == "" || body.AgentID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "resource and agent_id required"})
		return
	}
	if body.Project == "" {
		body.Project = "default"
	}

	job, conflict := srv.store.ClaimJob(body.Project, body.Resource, body.AgentID, body.PID)
	_ = srv.store.Persist()
	if conflict != nil {
		holder := srv.store.Agents[conflict.AgentID]
		resp := map[string]any{
			"error":  "busy",
			"holder": conflict,
		}
		if holder != nil {
			resp["agent"] = holder
		}
		writeJSON(w, http.StatusConflict, resp)
		return
	}

	writeJSON(w, http.StatusOK, job)
}

func (srv *Server) handleTouch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project  string `json:"project"`
		Resource string `json:"resource"`
		AgentID  string `json:"agent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if body.Project == "" {
		body.Project = "default"
	}

	job, ok := srv.store.Touch(body.Project, body.Resource, body.AgentID)
	_ = srv.store.Persist()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_holder"})
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (srv *Server) handleRelease(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project  string `json:"project"`
		Resource string `json:"resource"`
		AgentID  string `json:"agent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if body.Project == "" {
		body.Project = "default"
	}

	ok := srv.store.ReleaseJob(body.Project, body.Resource, body.AgentID)
	_ = srv.store.Persist()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_holder"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"released": true})
}

func (srv *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	jobs := srv.store.ListJobs(project, true)
	writeJSON(w, http.StatusOK, jobs)
}

func (srv *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	resource := r.URL.Query().Get("resource")
	if project == "" {
		project = "default"
	}
	job := srv.store.GetJob(project, resource)
	if job == nil || !srv.store.isJobActive(job) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "free"})
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (srv *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	agents := srv.store.ListAgents()
	writeJSON(w, http.StatusOK, agents)
}

func (srv *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			limit = n
		}
	}
	events := srv.store.ListEvents(limit)
	writeJSON(w, http.StatusOK, events)
}

func (srv *Server) handleRemoveJob(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	resource := r.URL.Query().Get("resource")
	if project == "" {
		project = "default"
	}
	ok := srv.store.RemoveJob(project, resource)
	_ = srv.store.Persist()
	writeJSON(w, http.StatusOK, map[string]bool{"removed": ok})
}

func (srv *Server) handleClearJobs(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	n := srv.store.ClearJobs(project)
	_ = srv.store.Persist()
	writeJSON(w, http.StatusOK, map[string]int{"cleared": n})
}

func (srv *Server) handlePruneAgents(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MaxAge float64 `json:"max_age"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if body.MaxAge < 0 {
		body.MaxAge = 1800
	}
	pruned := srv.store.PruneAgents(body.MaxAge)
	_ = srv.store.Persist()
	writeJSON(w, http.StatusOK, map[string]any{
		"pruned": len(pruned),
		"agents": pruned,
	})
}

func (srv *Server) handleDone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project  string `json:"project"`
		Resource string `json:"resource"`
		AgentID  string `json:"agent_id"`
		Note     string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if body.Resource == "" || body.AgentID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "resource and agent_id required"})
		return
	}
	if body.Project == "" {
		body.Project = "default"
	}

	done, _ := srv.store.MarkDone(body.Project, body.Resource, body.AgentID, body.Note)
	_ = srv.store.Persist()
	writeJSON(w, http.StatusOK, done)
}

func (srv *Server) handleListDone(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	limit := 50
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			limit = n
		}
	}
	done := srv.store.ListDone(project, limit)
	writeJSON(w, http.StatusOK, done)
}

// DefaultDBPath returns ~/.chowkidar/state.json.
func DefaultDBPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".chowkidar", "state.json")
}

// RunServer starts the HTTP server and blocks until shutdown.
func RunServer(cfg ServerConfig) error {
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if cfg.Port == 0 {
		cfg.Port = 8765
	}
	if cfg.DBPath == "" {
		cfg.DBPath = DefaultDBPath()
	}
	if cfg.StaleSec <= 0 {
		cfg.StaleSec = 900
	}

	store, err := NewStore(cfg.DBPath, cfg.StaleSec)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go store.StartPersistLoop(ctx)
	go store.StartSweeperLoop(ctx, 5*time.Second)

	// Persist after any crash recovery is loaded.
	_ = store.Persist()

	srv := NewServer(store, cfg)
	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	server := &http.Server{
		Addr:    addr,
		Handler: srv.router(),
	}

	done := make(chan error, 1)
	go func() {
		done <- server.ListenAndServe()
	}()

	endpointURL := fmt.Sprintf("http://%s", addr)
	fmt.Printf("chowkidar serving on %s\n", endpointURL)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case s := <-sig:
		fmt.Printf("\nreceived %v, shutting down...\n", s)
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		_ = server.Shutdown(shutdownCtx)
		_ = store.Persist()
		if cfg.PidFile != "" {
			_ = os.Remove(cfg.PidFile)
		}
	case err := <-done:
		if err != nil && err != http.ErrServerClosed {
			return err
		}
	}

	return nil
}
