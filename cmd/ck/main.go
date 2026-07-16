package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/nkapila6/chowkidar"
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

// chowkidarDir returns ~/.chowkidar, creating it if needed.
func chowkidarDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	dir := filepath.Join(home, ".chowkidar")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func pidFile() string { return filepath.Join(chowkidarDir(), "pid") }
func logFile() string { return filepath.Join(chowkidarDir(), "server.log") }

// resolveServerURL implements endpoint discovery resolution order:
// 1. explicit flag value (non-empty)
// 2. CHOWKIDAR_URL env var
// 3. default http://127.0.0.1:8765
func resolveServerURL(explicitFlag string) string {
	if explicitFlag != "" {
		return explicitFlag
	}
	if v := os.Getenv("CHOWKIDAR_URL"); v != "" {
		return v
	}
	return "http://127.0.0.1:8765"
}

// detectProject finds the project name for the current directory.
// Resolution: --project flag > CHOWKIDAR_PROJECT env > git root basename > cwd basename.
func detectProject(explicitFlag string) string {
	if explicitFlag != "" {
		return explicitFlag
	}
	if v := os.Getenv("CHOWKIDAR_PROJECT"); v != "" {
		return v
	}
	if out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output(); err == nil {
		root := strings.TrimSpace(string(out))
		if root != "" {
			return filepath.Base(root)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "unknown"
	}
	return filepath.Base(cwd)
}

// readPID reads the pid file if it exists.
func readPID() (int, bool) {
	data, err := os.ReadFile(pidFile())
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, false
	}
	return pid, true
}

// pidAlive reports whether a process is running.
func pidAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

// healthCheck hits the health endpoint.
func healthCheck(url string) bool {
	c := chowkidar.NewClient(url)
	resp, _, err := c.Do("GET", "/api/health", nil, nil)
	return err == nil && resp != nil && resp.StatusCode == 200
}

// waitForHealth polls the health endpoint until it succeeds or timeout.
func waitForHealth(url string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if healthCheck(url) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// waitForExit polls until the pid is gone or timeout.
func waitForExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func cmdRm(args []string) {
	fs := flag.NewFlagSet("rm", flag.ExitOnError)
	project := fs.String("project", "", "project name")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck rm <resource>")
		os.Exit(2)
	}
	c := chowkidar.NewClient(*server)
	removed, err := c.RemoveJob(*project, pos[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if removed {
		fmt.Println("removed:", *project+"/"+pos[0])
	} else {
		fmt.Println("not found:", *project+"/"+pos[0])
	}
}

func cmdClear(args []string) {
	fs := flag.NewFlagSet("clear", flag.ExitOnError)
	project := fs.String("project", "", "project name (clear all if empty)")
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	c := chowkidar.NewClient(*server)
	n, err := c.ClearJobs(*project)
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

	c := chowkidar.NewClient(*server)
	result, err := c.PruneAgents(*maxAge)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Printf("pruned: %d agents\n", result.Pruned)
	for _, id := range result.Agents {
		fmt.Println("  ", id)
	}
}

// resolveAgentID finds the agent id from --as flag, .agent-id file in cwd
// or parent dirs, or returns empty string if not found.
func resolveAgentID(explicitFlag string) string {
	if explicitFlag != "" {
		return explicitFlag
	}
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		p := filepath.Join(dir, ".agent-id")
		if data, err := os.ReadFile(p); err == nil {
			id := strings.TrimSpace(string(data))
			if id != "" {
				return id
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func genAgentID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		// Fall back to timestamp on crypto failure.
		return fmt.Sprintf("agent-%x", time.Now().UnixNano())
	}
	return "agent-" + hex.EncodeToString(b)
}

// genAgentIDWithPrefix generates an agent id with a given name prefix.
func genAgentIDWithPrefix(name string) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%s-%x", name, time.Now().UnixNano())
	}
	return name + "-" + hex.EncodeToString(b)
}

func usage() string {
	return `chowkidar - agent job board

Subcommands:
  serve [--host 127.0.0.1] [--port 8765] [--db PATH] [--stale 900]
        Start the daemon. Use --foreground (or -f) to block for debugging.
  serve status
        Check if the daemon is running.
  serve stop
        Stop the daemon.
  serve restart
        Stop if running, then start again.
  register <agent_id> [--label ...] [--server URL]
        Register an agent.
  init <resource> [--name opencode] [--no-claim] [--pid N] [--project X]
        [--server URL]
        Create a worker workspace with a persisted agent-id and optionally
        claim the resource. Subsequent ck commands in the workspace
        auto-discover the agent-id.
  claim <resource> [--as <agent_id>] [--pid N] [--project X] [--server URL]
        Try to claim a resource. Exits 1 if busy. Default pid is caller's
        ppid; use --pid 0 to disable pid-based auto-release.
  touch <resource> [--as <agent_id>] [--project X] [--server URL]
        Update last-seen for a held claim. Used for long-running tasks.
  release <resource> [--as <agent_id>] [--project X] [--server URL]
        Release a claim.
  done <resource> [--as <agent_id>] [--note "..."] [--project X] [--server URL]
        Mark a resource as finished. Releases it if held.
  who <resource> [--project X] [--server URL]
        Show who holds a resource, or "free".
  ls [--project X] [--server URL]
        List active jobs. No --project shows all projects.
  history [--project X] [--limit 50] [--server URL]
        Show recently completed tasks.
  agents [--server URL]
        List registered agents.
  events [--limit 100] [--server URL]
        Show recent event log.
  rm <resource> [--project X] [--server URL]
        Force-remove a job regardless of holder.
  clear [--project X] [--server URL]
        Remove all jobs, or only jobs in a project.
  prune [--max-age 1800] [--server URL]
        Manually prune idle agents.

Config:
  CHOWKIDAR_URL     Server URL (default http://127.0.0.1:8765).
  CHOWKIDAR_PROJECT Override auto-detected project name.
  --project X       Override project for a single command.
  .agent-id         Auto-discovered agent id (written by ck init).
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
	case "init":
		cmdInit(os.Args[2:])
	case "claim":
		cmdClaim(os.Args[2:])
	case "touch":
		cmdTouch(os.Args[2:])
	case "release":
		cmdRelease(os.Args[2:])
	case "done":
		cmdDone(os.Args[2:])
	case "who":
		cmdWho(os.Args[2:])
	case "ls":
		cmdList(os.Args[2:])
	case "history":
		cmdHistory(os.Args[2:])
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
	// Special-case sub-subcommands before flag parsing.
	if len(args) > 0 {
		switch args[0] {
		case "stop":
			cmdServeStop()
			return
		case "status":
			cmdServeStatus()
			return
		case "restart":
			cmdServeRestart()
			return
		}
	}

	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	host := fs.String("host", "127.0.0.1", "listen host")
	port := fs.Int("port", defaultPort, "listen port")
	db := fs.String("db", chowkidar.DefaultDBPath(), "state file path")
	stale := fs.Float64("stale", 900, "staleness threshold in seconds")
	foreground := fs.Bool("foreground", false, "run in foreground (do not daemonize)")
	f := fs.Bool("f", false, "shorthand for --foreground")
	daemon := fs.Bool("__daemon", false, "internal: run as daemon child")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	if *f {
		*foreground = true
	}

	cfg := chowkidar.ServerConfig{
		Host:     *host,
		Port:     *port,
		DBPath:   *db,
		StaleSec: *stale,
	}

	if *daemon {
		cfg.PidFile = pidFile()
		// Redirect stdio to log file so the daemon child is detached from terminal.
		_ = os.MkdirAll(chowkidarDir(), 0o755)
		logF, err := os.OpenFile(logFile(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			os.Stdin, _ = os.Open(os.DevNull)
			os.Stdout = logF
			os.Stderr = logF
		}
		if err := chowkidar.RunServer(cfg); err != nil {
			fmt.Fprintln(os.Stderr, "server error:", err)
			os.Exit(1)
		}
		return
	}

	if *foreground {
		if err := chowkidar.RunServer(cfg); err != nil {
			fmt.Fprintln(os.Stderr, "server error:", err)
			os.Exit(1)
		}
		return
	}

	// Daemon start path.
	url := fmt.Sprintf("http://%s:%d", *host, *port)
	if pid, ok := readPID(); ok && pidAlive(pid) && healthCheck(url) {
		fmt.Printf("chowkidar already running (pid %d)\n", pid)
		return
	}

	// Re-execute self as daemon child.
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: cannot find executable:", err)
		os.Exit(1)
	}
	exe, _ = filepath.EvalSymlinks(exe)

	childArgs := []string{
		exe,
		"serve",
		"--__daemon",
		"--host", *host,
		"--port", strconv.Itoa(*port),
		"--db", *db,
		"--stale", strconv.FormatFloat(*stale, 'f', -1, 64),
	}

	cmd := exec.Command(exe, childArgs[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "error: failed to start daemon:", err)
		os.Exit(1)
	}

	pid := cmd.Process.Pid
	_ = os.WriteFile(pidFile(), []byte(strconv.Itoa(pid)+"\n"), 0o644)

	if !waitForHealth(url, 2*time.Second) {
		fmt.Fprintln(os.Stderr, "error: daemon did not become healthy")
		_ = cmd.Process.Kill()
		_ = os.Remove(pidFile())
		os.Exit(1)
	}

	fmt.Printf("chowkidar started on %s (pid %d)\n", url, pid)
}

func cmdServeStop() {
	pid, ok := readPID()
	if !ok || !pidAlive(pid) {
		if ok {
			_ = os.Remove(pidFile())
		}
		fmt.Println("chowkidar not running")
		return
	}

	proc, _ := os.FindProcess(pid)
	if proc != nil {
		_ = proc.Signal(syscall.SIGTERM)
	}

	if waitForExit(pid, 5*time.Second) {
		fmt.Printf("chowkidar stopped (pid %d)\n", pid)
	} else {
		_ = proc.Kill()
		_ = waitForExit(pid, 1*time.Second)
		fmt.Printf("chowkidar stopped (pid %d)\n", pid)
	}
	_ = os.Remove(pidFile())
}

func cmdServeStatus() {
	pid, ok := readPID()
	url := resolveServerURL("")
	if !ok || !pidAlive(pid) || !healthCheck(url) {
		fmt.Println("chowkidar not running")
		return
	}
	fmt.Printf("chowkidar running (pid %d) at %s\n", pid, url)
}

func cmdServeRestart() {
	cmdServeStop()
	cmdServe([]string{})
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
	c := chowkidar.NewClient(*server)
	if _, err := c.Register(agentID, *label); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Println("registered:", agentID)
}

func cmdInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	name := fs.String("name", "opencode", "agent name prefix")
	noClaim := fs.Bool("no-claim", false, "do not claim the resource")
	pidFlag := fs.Int("pid", -1, "owning process pid (default caller's ppid; 0 disables pid liveness)")
	project := fs.String("project", "", "project name")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck init <resource> [--name opencode] [--no-claim] [--pid N] [--project X]")
		os.Exit(2)
	}
	resource := pos[0]

	agentID := genAgentIDWithPrefix(*name)

	// Create workspace folder.
	workspace := filepath.Join(".workers", agentID)
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "error: create workspace:", err)
		os.Exit(1)
	}

	// Write .agent-id file.
	agentIDPath := filepath.Join(workspace, ".agent-id")
	if err := os.WriteFile(agentIDPath, []byte(agentID+"\n"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "error: write .agent-id:", err)
		os.Exit(1)
	}

	c := chowkidar.NewClient(*server)

	// Register the agent with the server.
	if _, err := c.Register(agentID, *name); err != nil {
		fmt.Fprintln(os.Stderr, "error: register agent:", err)
		os.Exit(1)
	}

	fmt.Println("agent_id:", agentID)
	fmt.Println("workspace:", workspace)

	if *noClaim {
		return
	}

	pid := *pidFlag
	if pid < 0 {
		pid = os.Getppid()
	}

	job, err := c.Claim(*project, resource, agentID, pid)
	if err != nil {
		var ce *chowkidar.ConflictError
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
					fmt.Printf("BUSY: held by %s (%s) since %s\n", holder.AgentID, label, chowkidar.RelTime(holder.ClaimedAt))
				} else {
					fmt.Printf("BUSY: held by %s since %s\n", holder.AgentID, chowkidar.RelTime(holder.ClaimedAt))
				}
			}
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Printf("claimed: %s/%s (pid %d)\n", job.Project, job.Resource, job.PID)
}

func cmdClaim(args []string) {
	fs := flag.NewFlagSet("claim", flag.ExitOnError)
	as := fs.String("as", "", "agent id")
	pidFlag := fs.Int("pid", -1, "owning process pid (default caller's ppid; 0 disables pid liveness)")
	project := fs.String("project", "", "project name")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck claim <resource> [--as <agent_id>] [--pid N]")
		os.Exit(2)
	}
	resource := pos[0]

	agentID := resolveAgentID(*as)
	if agentID == "" {
		fmt.Fprintln(os.Stderr, "no agent-id found; run 'ck init <resource>' first or use --as <id>")
		os.Exit(1)
	}

	pid := *pidFlag
	if pid < 0 {
		pid = os.Getppid()
	}

	c := chowkidar.NewClient(*server)
	job, err := c.Claim(*project, resource, agentID, pid)
	if err != nil {
		var ce *chowkidar.ConflictError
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
					fmt.Printf("BUSY: held by %s (%s) since %s\n", holder.AgentID, label, chowkidar.RelTime(holder.ClaimedAt))
				} else {
					fmt.Printf("BUSY: held by %s since %s\n", holder.AgentID, chowkidar.RelTime(holder.ClaimedAt))
				}
			}
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Printf("claimed: %s/%s (pid %d)\n", job.Project, job.Resource, job.PID)
}

// errorAs checks if err matches target using type assertions.
func errorAs(err error, target any) bool {
	switch t := target.(type) {
	case **chowkidar.ConflictError:
		ce, ok := err.(*chowkidar.ConflictError)
		if ok {
			*t = ce
			return true
		}
	}
	return false
}

func cmdTouch(args []string) {
	fs := flag.NewFlagSet("touch", flag.ExitOnError)
	as := fs.String("as", "", "agent id")
	project := fs.String("project", "", "project name")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck touch <resource> [--as <agent_id>]")
		os.Exit(2)
	}
	agentID := resolveAgentID(*as)
	if agentID == "" {
		fmt.Fprintln(os.Stderr, "no agent-id found; run 'ck init <resource>' first or use --as <id>")
		os.Exit(1)
	}
	c := chowkidar.NewClient(*server)
	if _, err := c.Touch(*project, pos[0], agentID); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Println("ok")
}

func cmdRelease(args []string) {
	fs := flag.NewFlagSet("release", flag.ExitOnError)
	as := fs.String("as", "", "agent id")
	project := fs.String("project", "", "project name")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck release <resource> [--as <agent_id>]")
		os.Exit(2)
	}
	agentID := resolveAgentID(*as)
	if agentID == "" {
		fmt.Fprintln(os.Stderr, "no agent-id found; run 'ck init <resource>' first or use --as <id>")
		os.Exit(1)
	}
	c := chowkidar.NewClient(*server)
	if err := c.Release(*project, pos[0], agentID); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Println("released")
}

func cmdDone(args []string) {
	fs := flag.NewFlagSet("done", flag.ExitOnError)
	as := fs.String("as", "", "agent id")
	project := fs.String("project", "", "project name")
	server := fs.String("server", "", "server URL")
	note := fs.String("note", "", "completion note")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck done <resource> [--as <agent_id>] [--note \"...\"]")
		os.Exit(2)
	}
	resource := pos[0]
	agentID := resolveAgentID(*as)
	if agentID == "" {
		fmt.Fprintln(os.Stderr, "no agent-id found; run 'ck init <resource>' first or use --as <id>")
		os.Exit(1)
	}

	c := chowkidar.NewClient(*server)
	done, err := c.Done(*project, resource, agentID, *note)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	line := fmt.Sprintf("done: %s/%s", done.Project, done.Resource)
	if done.DurationSec > 0 {
		d := time.Duration(done.DurationSec * float64(time.Second))
		mins := int(d.Minutes())
		secs := int(d.Seconds()) % 60
		if mins > 0 {
			line += fmt.Sprintf(" (took %dm %ds)", mins, secs)
		} else {
			line += fmt.Sprintf(" (took %ds)", secs)
		}
	}
	fmt.Println(line)
}

func cmdWho(args []string) {
	fs := flag.NewFlagSet("who", flag.ExitOnError)
	project := fs.String("project", "", "project name")
	server := fs.String("server", "", "server URL")
	pos, _ := parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ck who <resource>")
		os.Exit(2)
	}
	c := chowkidar.NewClient(*server)
	job, err := c.GetJob(*project, pos[0])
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
	base := fmt.Sprintf("held by %s (pid %d) in %s, claimed %s, last seen %s",
		job.AgentID, job.PID, job.Project, chowkidar.RelTime(job.ClaimedAt), chowkidar.RelTime(job.LastSeen))
	if label != "" {
		base = fmt.Sprintf("held by %s (%s) (pid %d) in %s, claimed %s, last seen %s",
			job.AgentID, label, job.PID, job.Project, chowkidar.RelTime(job.ClaimedAt), chowkidar.RelTime(job.LastSeen))
	}
	fmt.Println(base)
}

func cmdList(args []string) {
	fs := flag.NewFlagSet("ls", flag.ExitOnError)
	project := fs.String("project", "", "project name (all if empty)")
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)

	c := chowkidar.NewClient(*server)
	jobs, err := c.ListJobs(*project)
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
	fmt.Fprintln(w, "PROJECT\tRESOURCE\tHOLDER\tPID\tCLAIMED\tLAST SEEN")
	for _, j := range jobs {
		holder := j.AgentID
		if l := labels[j.AgentID]; l != "" {
			holder += fmt.Sprintf(" (%s)", l)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", j.Project, j.Resource, holder, j.PID, chowkidar.RelTime(j.ClaimedAt), chowkidar.RelTime(j.LastSeen))
	}
	w.Flush()
}

func cmdHistory(args []string) {
	fs := flag.NewFlagSet("history", flag.ExitOnError)
	project := fs.String("project", "", "project name")
	limit := fs.Int("limit", 50, "max entries")
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)
	*project = detectProject(*project)

	c := chowkidar.NewClient(*server)
	done, err := c.ListDone(*project, *limit)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if len(done) == 0 {
		fmt.Println("(no completed tasks)")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PROJECT\tRESOURCE\tAGENT\tFINISHED\tDURATION\tNOTE")
	for _, d := range done {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", d.Project, d.Resource, d.AgentID, chowkidar.RelTime(d.FinishedAt), chowkidar.FormatDuration(d.DurationSec), d.Note)
	}
	w.Flush()
}

func cmdAgents(args []string) {
	fs := flag.NewFlagSet("agents", flag.ExitOnError)
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)

	c := chowkidar.NewClient(*server)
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
		fmt.Fprintf(w, "%s\t%s\t%s\n", a.AgentID, a.SessionLabel, chowkidar.RelTime(a.LastSeen))
	}
	w.Flush()
}

func cmdEvents(args []string) {
	fs := flag.NewFlagSet("events", flag.ExitOnError)
	limit := fs.Int("limit", 100, "event count")
	server := fs.String("server", "", "server URL")
	_, _ = parseCommand(fs, args)
	*server = resolveServerURL(*server)

	c := chowkidar.NewClient(*server)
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
	fmt.Fprintln(w, "TIME\tKIND\tAGENT\tRESOURCE\tDETAIL")
	for _, e := range events {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", chowkidar.RelTime(e.TS), e.Kind, e.AgentID, e.Resource, e.Detail)
	}
	w.Flush()
}
