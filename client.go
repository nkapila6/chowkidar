package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ConflictError signals that a resource is already held by someone else.
type ConflictError struct {
	Holder *Job
	Agent  *Agent
}

func (e *ConflictError) Error() string {
	if e.Agent != nil {
		return fmt.Sprintf("resource busy: held by %s (%s)", e.Agent.AgentID, e.Agent.SessionLabel)
	}
	return fmt.Sprintf("resource busy: held by %s", e.Holder.AgentID)
}

// Client talks to the chowkidar HTTP server.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// NewClient creates a client with a default timeout.
func NewClient(baseURL string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP:    &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *Client) do(method, path string, body any, out any) (*http.Response, []byte, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		bodyReader = bytes.NewReader(b)
	}

	u := c.BaseURL + path
	req, err := http.NewRequest(method, u, bodyReader)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp, nil, err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, data, fmt.Errorf("%s: %d: %s", path, resp.StatusCode, string(data))
	}

	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp, data, err
		}
	}
	return resp, data, nil
}

// Register tells the server an agent exists.
func (c *Client) Register(agentID, sessionLabel string) (*Agent, error) {
	var out Agent
	_, _, err := c.do("POST", "/api/agents/register", map[string]string{
		"agent_id":      agentID,
		"session_label": sessionLabel,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Claim tries to take ownership of a resource.
func (c *Client) Claim(project, resource, agentID string, ttlSec float64) (*Job, error) {
	var out Job
	resp, data, err := c.do("POST", "/api/jobs/claim", map[string]any{
		"project":  project,
		"resource": resource,
		"agent_id": agentID,
		"ttl_sec":  ttlSec,
	}, &out)
	if err == nil {
		return &out, nil
	}
	if resp != nil && resp.StatusCode == http.StatusConflict {
		var conflict struct {
			Error  string `json:"error"`
			Holder *Job   `json:"holder"`
			Agent  *Agent `json:"agent"`
		}
		if jsonErr := json.Unmarshal(data, &conflict); jsonErr == nil {
			return nil, &ConflictError{Holder: conflict.Holder, Agent: conflict.Agent}
		}
	}
	return nil, err
}

// Heartbeat renews a held resource.
func (c *Client) Heartbeat(project, resource, agentID string, ttlSec float64) (*Job, error) {
	var out Job
	resp, _, err := c.do("POST", "/api/jobs/heartbeat", map[string]any{
		"project":  project,
		"resource": resource,
		"agent_id": agentID,
		"ttl_sec":  ttlSec,
	}, &out)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("not holder")
		}
		return nil, err
	}
	return &out, nil
}

// Release drops a claim.
func (c *Client) Release(project, resource, agentID string) error {
	resp, data, err := c.do("POST", "/api/jobs/release", map[string]any{
		"project":  project,
		"resource": resource,
		"agent_id": agentID,
	}, nil)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return fmt.Errorf("not holder")
		}
		return fmt.Errorf("%s: %d: %s", "/api/jobs/release", resp.StatusCode, string(data))
	}
	return nil
}

// GetJob checks who holds a resource. Free returns (nil, nil).
func (c *Client) GetJob(project, resource string) (*Job, error) {
	var out Job
	u := fmt.Sprintf("/api/jobs/lookup?project=%s&resource=%s", url.QueryEscape(project), url.QueryEscape(resource))
	resp, data, err := c.do("GET", u, nil, &out)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: %d: %s", u, resp.StatusCode, string(data))
	}
	return &out, nil
}

// ListJobs returns active jobs. Empty project means all projects.
func (c *Client) ListJobs(project string) ([]*Job, error) {
	var out []*Job
	u := "/api/jobs"
	if project != "" {
		u += "?project=" + url.QueryEscape(project)
	}
	_, _, err := c.do("GET", u, nil, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListAgents returns all registered agents.
func (c *Client) ListAgents() ([]*Agent, error) {
	var out []*Agent
	_, _, err := c.do("GET", "/api/agents", nil, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RemoveJob force-removes a job regardless of holder.
func (c *Client) RemoveJob(project, resource string) (bool, error) {
	var out struct {
		Removed bool `json:"removed"`
	}
	u := fmt.Sprintf("/api/jobs/lookup?project=%s&resource=%s", url.QueryEscape(project), url.QueryEscape(resource))
	_, _, err := c.do("DELETE", u, nil, &out)
	if err != nil {
		return false, err
	}
	return out.Removed, nil
}

// ClearJobs removes jobs. Empty project means all projects.
func (c *Client) ClearJobs(project string) (int, error) {
	var out struct {
		Cleared int `json:"cleared"`
	}
	u := "/api/jobs/clear"
	if project != "" {
		u += "?project=" + url.QueryEscape(project)
	}
	_, _, err := c.do("POST", u, nil, &out)
	if err != nil {
		return 0, err
	}
	return out.Cleared, nil
}

// PruneResult holds the result of a prune operation.
type PruneResult struct {
	Pruned int      `json:"pruned"`
	Agents []string `json:"agents"`
}

// PruneAgents manually prunes idle agents.
func (c *Client) PruneAgents(maxAge float64) (*PruneResult, error) {
	var out PruneResult
	_, _, err := c.do("POST", "/api/agents/prune", map[string]float64{
		"max_age": maxAge,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListEvents returns recent events.
func (c *Client) ListEvents(limit int) ([]Event, error) {
	u := fmt.Sprintf("/api/events?limit=%s", strconv.Itoa(limit))
	var out []Event
	_, _, err := c.do("GET", u, nil, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Done reports a completed resource claim.
func (c *Client) Done(project, resource, agentID, note string) (*DoneTask, error) {
	var out DoneTask
	_, _, err := c.do("POST", "/api/jobs/done", map[string]any{
		"project":  project,
		"resource": resource,
		"agent_id": agentID,
		"note":     note,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListDone returns recent done tasks. Empty project means all projects.
func (c *Client) ListDone(project string, limit int) ([]DoneTask, error) {
	var out []DoneTask
	u := "/api/done"
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	_, _, err := c.do("GET", u, nil, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}
