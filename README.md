# chowkidar

A localhost job board for autonomous agents to avoid colliding on shared resources. The name comes from Hindi: chowkidar means watchman or guard. The binary is called `ck`.

## What it is

You have multiple agents working across many repos. They can step on each other: two agents run `git rebase` on the same repo, two write to the same CSV, two pull the same model weights. Chowkidar does not assign work and does not dispatch tasks. It answers one question: "Is anyone else using this resource right now?"

One server runs on your machine. Every agent, in every repo, talks to the same server. The dashboard shows all projects, all active jobs, all agents, in one place. You start the server once and forget about it.

Agents claim a resource before touching it. If another live claim exists, the agent is told "busy" and reroutes. When done, the agent releases the claim and optionally records what it accomplished. If an agent crashes, its claims auto-release via PID liveness checking. No manual cleanup needed for dead agents.

## Install

```
go install github.com/nkapila6/chowkidar/cmd/ck@latest
```

This puts a binary named `ck` in your GOPATH. Make sure `$HOME/go/bin` is on your PATH.

Or build locally:

```
git clone https://github.com/nkapila6/chowkidar.git
cd chowkidar
go build -o ck ./cmd/ck/
```

## Quick start

Start the server (it backgrounds itself, no terminal needed):

```
ck serve
```

Create a worker workspace and claim a resource:

```
ck init paper-bioprobench
```

Output:

```
agent_id: opencode-a1b2c3d4
workspace: .workers/opencode-a1b2c3d4
claimed: icmlhf/paper-bioprobench (pid 12345)
```

Work from inside the workspace. No `--as` flag needed, the agent-id is auto-discovered from `.agent-id`:

```
cd .workers/opencode-a1b2c3d4
ck who paper-bioprobench
ck touch paper-bioprobench
ck done paper-bioprobench --note "4/5 claims verified"
```

Check the dashboard: http://127.0.0.1:8765/

## How it works

**One server, all projects.** A single `ck serve` process handles every repo on your machine. State lives at `~/.chowkidar/state.json`. Each job is tagged with a project name (auto-detected from the git repo name), so `icmlhf/paper-foo` and `chowkidar/paper-foo` are independent.

**Worker workspaces.** `ck init <resource>` creates a `.workers/<name>-<id>/` folder with a `.agent-id` file. All `ck` commands run from inside that folder auto-discover the agent-id by walking up the directory tree. No need to pass `--as` on every command. No way to hallucinate or forget an id.

**PID-based auto-cleanup.** Each claim records the owning process's PID. A sweeper goroutine checks every 5 seconds: if the PID is dead, the job is released. If you kill an agent, its resources free themselves within 5 seconds.

**Staleness threshold.** If a job is not touched within `--stale` seconds (default 900 = 15 minutes), it auto-releases. `ck touch` resets the timer. This catches hung agents that are still running but not making progress. Use `--pid 0` on claim to disable PID tracking for manual-only jobs.

**Done tracking.** `ck done` releases the claim and records a completed task with duration and a note. Completed tasks show up in `ck history` and on the dashboard. This is how you see what's been accomplished across all projects.

**Advisory enforcement.** The board reports status but cannot stop a rogue process from touching a resource. Agents must check before acting. This is a convention, not a lock.

## CLI reference

### Server

```
ck serve [--port 8765] [--stale 900]    start daemon (background)
ck serve --foreground                     run in foreground (debugging)
ck serve status                           check if running
ck serve stop                             stop daemon
ck serve restart                          restart daemon
```

### Worker setup

```
ck init <resource> [--name opencode] [--no-claim] [--pid N]
    Create a .workers/<name>-<id>/ workspace with .agent-id and claim the resource.
    --name sets the agent name prefix (default: opencode).
    --no-claim creates the workspace without claiming.
    --pid N tracks a specific PID (default: caller's parent process).
    --pid 0 disables PID-based auto-release.
```

### Claims

```
ck claim <resource> [--as <id>] [--pid N]
    Claim a resource. Exits 1 if busy. Needs --as or .agent-id file.
ck touch <resource> [--as <id>]
    Update last-seen. Use for long-running tasks.
ck release <resource> [--as <id>]
    Release a claim without recording.
ck done <resource> [--as <id>] [--note "..."]
    Release and record completion with duration and note.
```

### Queries

```
ck who <resource>                         who holds it?
ck ls [--project X]                       all active jobs (or filter by project)
ck history [--project X] [--limit 50]     completed tasks
ck agents                                 registered agents
ck events [--limit 100]                   audit log
```

### Cleanup

```
ck rm <resource>                          force-remove a stuck job
ck clear [--project X]                    wipe all jobs (or one project)
ck prune [--max-age 1800]                 remove idle agents
```

### Without ck init

If you prefer not to create a workspace, pass `--as <id>` explicitly:

```
ck claim paper-foo --as my-session
ck touch paper-foo --as my-session
ck done paper-foo --as my-session --note "done"
```

## Config

| Setting | Default | Description |
|---------|---------|-------------|
| `CHOWKIDAR_URL` | `http://127.0.0.1:8765` | Server URL |
| `CHOWKIDAR_PROJECT` | git repo basename | Override project name |
| `--server URL` | | Override server URL for one command |
| `--project X` | | Override project for one command |
| `.agent-id` | | Auto-discovered agent id (written by `ck init`) |
| `--stale N` | 900 | Staleness threshold in seconds (on `ck serve`) |

## State

All state is global at `~/.chowkidar/`:

- `state.json` - jobs, agents, done tasks, events
- `pid` - daemon PID (removed on clean shutdown)
- `server.log` - daemon stdout/stderr

State persists every 10 seconds and on every mutating call. On crash recovery, the server loads `state.json` on startup.

## Dashboard

Open http://127.0.0.1:8765/ in your browser. Shows:

- Active jobs across all projects (with PID, claimed time, last seen)
- Recently completed tasks (with duration and notes)
- Registered agents
- Event log (claims, releases, expirations, touches)

Auto-refreshes every 3 seconds.

## Add to your project

Add `.workers/` to your project's `.gitignore`:

```
echo '.workers/' >> .gitignore
```

Tell agents about chowkidar in your `AGENTS.md`:

```markdown
## Coordination: chowkidar

A `ck serve` server runs on this machine. Before working on a shared
resource, claim it:

    ck init paper-<slug>

If BUSY, pick a different resource. When done:

    ck done paper-<slug> --note "result summary"

Dashboard: http://127.0.0.1:8765/
```

## Zero dependencies

Standard library only. No CGO, no SQLite, no frameworks. One static binary.