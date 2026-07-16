# chowkidar

Localhost job board for autonomous agents. Stdlib-only Go, single binary,
zero deps. Not a task queue, not a work dispatcher. Just collision avoidance:
agents claim shared resources before touching them so they don't clobber
each other.

## Layout

```
chowkidar/
  main.go       - CLI entrypoint, subcommand dispatch, flag parsing, daemon mode
  store.go      - in-memory state (sync.RWMutex) + JSON persistence to ~/.chowkidar/state.json
  server.go     - net/http server, Go 1.22 routing, signal handling, sweeper/persist goroutines
  client.go     - HTTP client used by CLI commands to talk to the server
  dashboard.go  - dark-theme HTML dashboard at GET / (auto-refresh via meta refresh)
  go.mod        - module github.com/nkapila6/chowkidar, no deps
  README.md     - user-facing docs
```

Flat layout, all files in package `main` at the repo root. No `cmd/`, no
`internal/`, no third-party deps.

## Build and run

```
go build -o ck .
./ck serve --port 8765
```

`ck serve` backgrounds itself by default. It re-executes its own binary with
`--__daemon`, redirects stdout/stderr to `~/.chowkidar/server.log`, and writes
the child PID to `~/.chowkidar/pid`. Use `--foreground` or `-f` to block for
debugging.

`ck init <resource>` creates a worker workspace with a persisted agent-id:

```
./ck init paper-foo
# -> agent_id: opencode-a1b2c3d4
# -> workspace: .workers/opencode-a1b2c3d4
# -> claimed: ck-test/paper-foo (pid 12345)
```

## How it works

One global server per machine. The server holds in-memory state guarded by a
`sync.RWMutex` and persists to `~/.chowkidar/state.json` every 10s if dirty
(and on every mutating call, and on clean shutdown via SIGINT/SIGTERM).

Agent-id persistence via `.agent-id` file: `ck init <resource>` creates a
`.workers/<name>-<id>/` folder with a `.agent-id` file inside. All `ck`
commands auto-discover the agent-id by walking up from cwd looking for
`.agent-id`. This prevents LLM hallucination and forgetting of agent ids.
The `--as` flag still works as an explicit override.

Four data structures:
- **agents** - map[agent_id]*Agent. Registered once, reused across claims.
- **jobs** - map[project+"/"+resource]*Job. One active job per project+resource
  pair. Active means the PID is alive AND last_seen is within the staleness
  threshold. Inactive jobs are treated as free.
- **done** - capped slice of DoneTask (last 1000). Records finished work with
  duration and note.
- **events** - append-only slice, last 500. Audit log of every claim/release/
  touch/expire/prune/register/done.

Project resolution order: `--project` flag > `CHOWKIDAR_PROJECT` env > git root
basename > cwd basename. Jobs are always keyed by `project/resource`.

Claim logic: if an active job exists for the same project+resource and is held
by a different agent, return 409 conflict. Same agent = renewal (updates PID and
last_seen). Inactive job = overwrite. There is no TTL extension because there
is no TTL.

A job is active if `syscall.Kill(pid, 0)` succeeds and `now - last_seen <=
staleness_threshold`. If `pid <= 0`, PID checks are skipped and the job is
active purely by staleness. `pid 0` is an escape hatch for manual-only jobs.

`ck touch` updates `last_seen`. It is intended for long-running tasks that may
outlive the default 15 minute staleness threshold.

`ck done` records a DoneTask. If the caller currently holds the job, it is
released and DurationSec is computed from ClaimedAt to FinishedAt. If not held,
the done task is still recorded but duration is 0.

## Decisions

- **Go + stdlib only, no CGO, no SQLite.** Keeps it a clean static binary with
  zero build complexity. In-memory + JSON persistence is enough for a localhost
  tool with low traffic and a single server process. SQLite would have added
  CGO and a dependency for no real benefit at this scale.
- **In-memory, not file-locked direct access.** A live server gives us the HTTP
  API and the dashboard for free. File-locking approaches (flock) can't serve a
  web UI and get awkward under concurrent reads.
- **PID liveness + staleness instead of TTL + heartbeats.** Simpler model: the
  job dies with the process, or if the process stops touching the board. No
  need to negotiate TTL durations or run heartbeats for short tasks. `ck touch`
  handles the rare long task that exceeds the staleness window. This removes
  the `--sweep` flag and the "should I enable expiry?" decision.
- **Advisory enforcement.** The board reports status; it can't stop a rogue
  process from touching a resource. Agents must check before acting. This is
  the right tradeoff: no filesystem hooks, no kernel integration, just a
  convention enforced by agent cooperation.
- **Global, not repo-wise.** State in `~/.chowkidar/` and a fixed default URL
  means one server serves all projects. Agents from any repo talk to the same
  server. Project scoping prevents `paper-foo` in repo A from colliding with
  `paper-foo` in repo B.
- **Daemon via re-execution with Setpgid.** Go has no fork. Re-exec avoids
  double-start and lets the child survive terminal close. Setpgid prevents the
  child from receiving SIGHUP when the parent's pty closes.
- **Agent-id persistence via .agent-id file.** Prevents LLM hallucination and
  forgetting of agent ids. The id is written to a file by `ck init` and
  auto-discovered by all subsequent commands via directory walk-up. The `--as`
  flag remains as an explicit override. This replaces the old auto-generation
  behavior in `ck claim` which produced unpredictable ids that agents could
  not reliably recall.

## Gotchas

- `ck serve` backgrounds by default. Use `ck serve --foreground` if you want
  logs in the terminal.
- Daemon stdout/stderr goes to `~/.chowkidar/server.log`, not the terminal.
- The PID file at `~/.chowkidar/pid` is removed on clean shutdown. If the
  server crashes or is killed with SIGKILL, the file lingers. `ck serve status`
  checks both PID liveness and health, so stale PIDs are reported as "not
  running".
- Events are capped at 500. Old events are dropped silently. This is enough for
  an audit trail during a work session but not for long-term history.
- Done tasks are capped at 1000. Oldest entries are trimmed.
- `ck claim` defaults to tracking the caller's PPID. If `ck` is run from a
  shell that is a child of the agent, the agent's PID is tracked. Use `--pid N`
  to override or `--pid 0` for a manual-only job.
- A zombie process may still pass `syscall.Kill(pid, 0)` until it is reaped. In
  practice this is acceptable because the agent is effectively dead.
- `ck clear` removes jobs but does not touch agents. Use `ck prune` to
  clean up idle agents separately.
- Project auto-detection runs `git rev-parse --show-toplevel`. In a directory
  that is not inside a git repo, it falls back to the cwd basename.

## Testing it manually

```
mkdir -p /tmp/ck-test && cd /tmp/ck-test
git init .                      # optional, gives project "ck-test"
ck serve --port 8765
ck init foo                     # creates .workers/opencode-<id>/, claims foo
cd .workers/opencode-*/         # agent-id auto-discovered from .agent-id
ck who foo                      # no --as needed
ck touch foo                    # no --as needed
ck done foo --note "finished"   # no --as needed
cd /tmp/ck-test
ck claim bar --as bot1          # explicit --as still works
ck who bar
ck claim bar --as bot2          # BUSY, exit 1
ck done bar --as bot1 --note "finished"
ck history
ck rm bar                       # force remove if still held
ck clear                        # remove all jobs
ck prune --max-age 0            # prune all idle agents
ck serve stop
```

## Publishing

Already on GitHub at https://github.com/nkapila6/chowkidar. Install via
`go install github.com/nkapila6/chowkidar@latest`.

## TODO / future ideas

- WebSocket/SSE for live dashboard updates instead of meta refresh polling.
- `ck watch` command that streams events to the terminal (like `tail -f`).
- Multi-resource claims (claim a folder AND a git branch atomically).
- Prometheus metrics endpoint.
