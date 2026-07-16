package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
)

const defaultPort = 8765

// parseCommand splits args into flags and positional arguments, then parses the
// flags. This lets users put flags after positional args (e.g. ck claim foo --as bar).
func parseCommand(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, positional []string
	for i := 0; i < len(args); {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			i++
			continue
		}
		flags = append(flags, arg)
		if !strings.Contains(arg, "=") {
			// All our flags take a value; consume the next token.
			if i+1 < len(args) {
				flags = append(flags, args[i+1])
				i += 2
				continue
			}
		}
		i++
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	return positional, nil
}

func expandPath(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	return p
}

// resolveServerURL implements endpoint discovery resolution order:
// 1. explicit flag value (non-empty)
// 2. CHOWKIDAR_URL env var
// 3. .chowkidar/endpoint file in cwd
// 4. default http://127.0.0.1:8765
func resolveServerURL(explicitFlag string) string {
	if explicitFlag != "" {
		return explicitFlag
	}
	if v := os.Getenv("CHOWKIDAR_URL"); v != "" {
		return v
	}
	if data, err := os.ReadFile(".chowkidar/endpoint"); err == nil {
		url := strings.TrimSpace(string(data))
		if url != "" {
			return url
		}
	}
	return "http://127.0.0.1:8765"
}

func cmdRm(args []string) {
	fs := flag.NewFlagSet("rm", flag.ExitOnError)
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck rm <resource>")
		os.Exit(2)
	}
	c := NewClient(*server)
	removed, err := c.RemoveJob(pos[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if removed {
		fmt.Println("removed:", pos[0])
	} else {
		fmt.Println("not found:", pos[0])
	}
}

func cmdClear(args []string) {
	fs := flag.NewFlagSet("clear", flag.ExitOnError)
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)

	c := NewClient(*server)
	n, err := c.ClearJobs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Printf("cleared: %d jobs\n", n)
}

func cmdPrune(args []string) {
	fs := flag.NewFlagSet("prune", flag.ExitOnError)
	maxAge := fs.Float64("max-age", 1800, "max agent idle age in seconds")
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)

	c := NewClient(*server)
	result, err := c.PruneAgents(*maxAge)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Printf("pruned: %d agents\n", result.Pruned)
	for _, id := range result.Agents {
		fmt.Println(" ", id)
	}
}

func genAgentID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		// Fall back to timestamp on crypto failure.
		return fmt.Sprintf("agent-%x", time.Now().UnixNano())
	}
	return "agent-" + hex.EncodeToString(b)
}

func usage() string {
	return `chowkidar - agent job board

Subcommands:
  serve [--host 127.0.0.1] [--port 8765] [--db PATH] [--sweep] [--max-age 1800]
        Start the registry server. --sweep enables auto-expiry (off by default).
  register <agent_id> [--label ...] [--server URL]
        Register an agent.
  claim <resource> [--as <agent_id>] [--ttl 600] [--server URL]
        Try to claim a resource. Exits 1 if busy.
  heartbeat <resource> --as <agent_id> [--ttl 600] [--server URL]
        Renew a claim.
  release <resource> --as <agent_id> [--server URL]
        Release a claim.
  who <resource> [--server URL]
        Show who holds a resource, or "free".
  ls [--server URL]
        List active jobs.
  agents [--server URL]
        List registered agents.
  events [--limit 100] [--server URL]
        Show recent event log.
  rm <resource> [--server URL]
        Force-remove a job regardless of holder.
  clear [--server URL]
        Remove all jobs.
  prune [--max-age 1800] [--server URL]
        Manually prune idle agents.

Config:
  CHOWKIDAR_URL   Server URL (default http://127.0.0.1:8765).
  .chowkidar/endpoint  Auto-discovered server URL (written by serve).
`
}

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage())
		return
	}

	sub := os.Args[1]
	if sub == "-h" || sub == "--help" || sub == "help" {
		fmt.Print(usage())
		return
	}

	switch sub {
	case "serve":
		cmdServe(os.Args[2:])
	case "register":
		cmdRegister(os.Args[2:])
	case "claim":
		cmdClaim(os.Args[2:])
	case "heartbeat":
		cmdHeartbeat(os.Args[2:])
	case "release":
		cmdRelease(os.Args[2:])
	case "who":
		cmdWho(os.Args[2:])
	case "ls":
		cmdList(os.Args[2:])
	case "agents":
		cmdAgents(os.Args[2:])
	case "events":
		cmdEvents(os.Args[2:])
	case "rm":
		cmdRm(os.Args[2:])
	case "clear":
		cmdClear(os.Args[2:])
	case "prune":
		cmdPrune(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n\n%s", sub, usage())
		os.Exit(2)
	}
}

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	host := fs.String("host", "127.0.0.1", "listen host")
	port := fs.Int("port", defaultPort, "listen port")
	db := fs.String("db", ".chowkidar/state.json", "state file path (relative to cwd)")
	sweep := fs.Bool("sweep", false, "enable auto-expiry sweeper goroutine")
	maxAge := fs.Float64("max-age", 1800, "max agent idle age in seconds (only with --sweep)")
	_, _ = parseCommand(fs, args)

	cfg := ServerConfig{
		Host:   *host,
		Port:   *port,
		DBPath: *db,
		MaxAge: *maxAge,
		Sweep:  *sweep,
	}
	if err := RunServer(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "server error:", err)
		os.Exit(1)
	}
}

func cmdRegister(args []string) {
	fs := flag.NewFlagSet("register", flag.ExitOnError)
	label := fs.String("label", "", "session label")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck register <agent_id>")
		os.Exit(2)
	}
	agentID := pos[0]
	c := NewClient(*server)
	if _, err := c.Register(agentID, *label); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Println("registered:", agentID)
}

func cmdClaim(args []string) {
	fs := flag.NewFlagSet("claim", flag.ExitOnError)
	as := fs.String("as", "", "agent id")
	ttl := fs.Float64("ttl", 600, "claim TTL in seconds")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck claim <resource> [--as <agent_id>] [--ttl 600]")
		os.Exit(2)
	}
	resource := pos[0]

	generated := false
	if *as == "" {
		*as = genAgentID()
		generated = true
		fmt.Println("agent_id:", *as)
	}

	c := NewClient(*server)
	if generated {
		// Ensure the agent exists with a friendly label.
		if _, err := c.Register(*as, ""); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	}
	job, err := c.Claim(resource, *as, *ttl)
	if err != nil {
		var ce *ConflictError
		if ok := errorAs(err, &ce); ok {
			holder := ce.Holder
			if holder == nil {
				fmt.Println("BUSY")
			} else {
				label := ""
				if ce.Agent != nil {
					label = ce.Agent.SessionLabel
				}
				if label != "" {
					fmt.Printf("BUSY: held by %s (%s) since %s\n", holder.AgentID, label, relTime(holder.ClaimedAt))
				} else {
					fmt.Printf("BUSY: held by %s since %s\n", holder.AgentID, relTime(holder.ClaimedAt))
				}
			}
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Println("claimed:", job.Resource)
}

// errorAs checks if err matches target using type assertions.
func errorAs(err error, target any) bool {
	switch t := target.(type) {
	case **ConflictError:
		ce, ok := err.(*ConflictError)
		if ok {
			*t = ce
			return true
		}
	}
	return false
}

func cmdHeartbeat(args []string) {
	fs := flag.NewFlagSet("heartbeat", flag.ExitOnError)
	as := fs.String("as", "", "agent id")
	ttl := fs.Float64("ttl", 600, "heartbeat TTL in seconds")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)

	if len(pos) < 1 || *as == "" {
		fmt.Fprintln(os.Stderr, "usage: ck heartbeat <resource> --as <agent_id>")
		os.Exit(2)
	}
	c := NewClient(*server)
	if _, err := c.Heartbeat(pos[0], *as, *ttl); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Println("ok")
}

func cmdRelease(args []string) {
	fs := flag.NewFlagSet("release", flag.ExitOnError)
	as := fs.String("as", "", "agent id")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)

	if len(pos) < 1 || *as == "" {
		fmt.Fprintln(os.Stderr, "usage: ck release <resource> --as <agent_id>")
		os.Exit(2)
	}
	c := NewClient(*server)
	if err := c.Release(pos[0], *as); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Println("released")
}

func cmdWho(args []string) {
	fs := flag.NewFlagSet("who", flag.ExitOnError)
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck who <resource>")
		os.Exit(2)
	}
	c := NewClient(*server)
	job, err := c.GetJob(pos[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if job == nil {
		fmt.Println("free")
		return
	}
	agents, _ := c.ListAgents()
	label := ""
	for _, a := range agents {
		if a.AgentID == job.AgentID {
			label = a.SessionLabel
			break
		}
	}
	if label != "" {
		fmt.Printf("held by %s (%s), claimed %s, expires in %s\n", job.AgentID, label, relTime(job.ClaimedAt), relFuture(job.ExpiresAt))
	} else {
		fmt.Printf("held by %s, claimed %s, expires in %s\n", job.AgentID, relTime(job.ClaimedAt), relFuture(job.ExpiresAt))
	}
}

func cmdList(args []string) {
	fs := flag.NewFlagSet("ls", flag.ExitOnError)
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)

	c := NewClient(*server)
	jobs, err := c.ListJobs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if len(jobs) == 0 {
		fmt.Println("(no active jobs)")
		return
	}

	agents, _ := c.ListAgents()
	labels := make(map[string]string)
	for _, a := range agents {
		labels[a.AgentID] = a.SessionLabel
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "RESOURCE\tHOLDER\tCLAIMED\tEXPIRES")
	for _, j := range jobs {
		holder := j.AgentID
		if l := labels[j.AgentID]; l != "" {
			holder += fmt.Sprintf(" (%s)", l)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", j.Resource, holder, relTime(j.ClaimedAt), relFuture(j.ExpiresAt))
	}
	w.Flush()
}

func cmdAgents(args []string) {
	fs := flag.NewFlagSet("agents", flag.ExitOnError)
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)

	c := NewClient(*server)
	agents, err := c.ListAgents()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if len(agents) == 0 {
		fmt.Println("(no registered agents)")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "AGENT\tLABEL\tLAST SEEN")
	for _, a := range agents {
		fmt.Fprintf(w, "%s\t%s\t%s\n", a.AgentID, a.SessionLabel, relTime(a.LastSeen))
	}
	w.Flush()
}

func cmdEvents(args []string) {
	fs := flag.NewFlagSet("events", flag.ExitOnError)
	limit := fs.Int("limit", 100, "event count")
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)

	c := NewClient(*server)
	events, err := c.ListEvents(*limit)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if len(events) == 0 {
		fmt.Println("(no events)")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TIME\tKIND\tAGENT\tRESOURCE")
	for _, e := range events {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", relTime(e.TS), e.Kind, e.AgentID, e.Resource)
	}
	w.Flush()
}
