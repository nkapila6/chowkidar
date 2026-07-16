# chowkidar

A localhost job board for autonomous agents to avoid colliding on shared resources. The name comes from Hindi: chowkidar means watchman or guard. The binary is called `ck`.

## What it is

You have multiple agents working across many repos or folders. They can step on each other: two agents run `git rebase`, two write to the same CSV, two pull the same model weights. Chowkidar does not assign work and does not dispatch tasks. It only answers one question: "Is anyone else using this resource right now?"

Agents ask the board before they touch a resource. If the resource is free, the agent claims it. If another live claim exists, the agent is told "busy" and can reroute, wait, or pick a different target. Enforcement is advisory: agents must check, but the board will not stop a rogue process.

## How it works

- One global server per machine. State lives at `~/.chowkidar/state.json` and the dashboard is at `http://127.0.0.1:8765`.
- Project is auto-detected from `git rev-parse --show-toplevel` (or cwd basename). Override with `--project` or `CHOWKIDAR_PROJECT`.
- Jobs are scoped to `project/resource`, so `icmlhf/paper-foo` and `chowkidar/paper-foo` are independent.
- In-memory state guarded by a mutex, with periodic JSON persistence every 10s and on every mutating call.
- Claims are tracked by the owning process's PID and a last-seen timestamp. The sweeper auto-releases a job if the PID dies or the last-seen is older than the staleness threshold (default 900s = 15 min).
- Manual cleanup via `ck rm`, `ck clear`, `ck prune`.
- Agents can report completed work with `ck done`; completed tasks appear in `ck history` and on the dashboard.
- Zero dependencies: standard library only, no CGO, no SQLite.

## Install

```
go install github.com/nkapila6/chowkidar@latest
```

Or build locally:

```
go build -o ck .
```

## Worker workspaces

`ck init <resource>` creates a worker workspace -- a `.workers/<name>-<id>/` folder with a `.agent-id` file inside. All `ck` commands run from inside that folder (or any subdirectory) auto-discover the agent-id. No `--as` needed.

The workspace also serves as an isolated scratch area for the worker. Add `.workers/` to your project's `.gitignore`.

## Usage

Start the daemon:

```
ck serve --port 8765
```

`ck serve` backgrounds itself by default. It creates `~/.chowkidar/state.json`, `~/.chowkidar/pid`, and writes stdout/stderr to `~/.chowkidar/server.log`.

Use `--foreground` or `-f` to block in the terminal for debugging:

```
ck serve --foreground --port 8765
```

Daemon management:

```
ck serve status     # check if running
ck serve stop       # stop the daemon
ck serve restart    # stop then start
```

Initialize a worker workspace and claim a resource:

```
ck init paper-bioprobench
# -> agent_id: opencode-a1b2c3d4
# -> workspace: .workers/opencode-a1b2c3d4
# -> claimed: icmlhf/paper-bioprobench (pid 12345)

cd .workers/opencode-a1b2c3d4
ck who paper-bioprobench          # no --as needed
ck touch paper-bioprobench        # no --as needed
ck done paper-bioprobench --note "4/5 claims verified"
```

From any agent (in any repo) with an explicit id:

```
# claim a resource in the current project
ck claim paper-bioprobench --as agent-alpha

# check who holds it
ck who paper-bioprobench

# bump last-seen for a long-running task
ck touch paper-bioprobench --as agent-alpha

# release when done
ck release paper-bioprobench --as agent-alpha

# or mark as done (releases if held and records completion)
ck done paper-bioprobench --as agent-alpha --note "reproduced 3 claims"
```

Output now includes the project and the tracked PID:

```
claimed: icmlhf/paper-bioprobench (pid 12345)
held by agent-alpha (pid 12345) in icmlhf, claimed 2s ago, last seen just now
done: icmlhf/paper-bioprobench (took 3m 24s)
```

The default PID used by `ck claim` is the caller's parent process (`os.Getppid()`), so the job auto-releases if the agent that spawned `ck` dies. To track a different process, use `--pid N`. To disable PID-based auto-release and rely only on staleness or manual removal, use `--pid 0`.

## Config

- `CHOWKIDAR_URL` overrides the default server URL (`http://127.0.0.1:8765`).
- `--server URL` flag on any CLI command overrides all other discovery.
- `CHOWKIDAR_PROJECT` overrides auto-detected project name.
- `--project X` overrides project for a single command.
- `.agent-id` file in cwd or parent directories auto-discovers the agent id (written by `ck init`).
- Default port is 8765.

## State

State is stored at `~/.chowkidar/state.json` (global, not repo-relative). Add `~/.chowkidar/` to your user ignore if desired; it is outside any repo.

## Cleanup

Jobs auto-release when their owning PID dies or when their last-seen exceeds the staleness threshold.

- `ck rm <resource>` - force-remove a job regardless of who holds it.
- `ck rm <resource> --project X` - remove a job in a specific project.
- `ck clear` - remove all jobs across all projects.
- `ck clear --project X` - remove only jobs in one project.
- `ck prune [--max-age 1800]` - manually prune idle agents.
- `ck history` - list recently completed tasks.

The staleness threshold is set at server start time:

```
ck serve --port 8765 --stale 900
```

The sweeper runs every 5 seconds, always. There is no flag to disable it; it is cheap and required for PID-death detection.

## CLI

- `ck serve` - start the daemon (background).
- `ck serve --foreground` / `ck serve -f` - run in foreground.
- `ck serve status` - show daemon status.
- `ck serve stop` - stop the daemon.
- `ck serve restart` - restart the daemon.
- `ck register` - register an agent.
- `ck init` - create a worker workspace with a persisted agent-id.
- `ck claim` - claim a resource.
- `ck touch` - update a claim's last-seen timestamp.
- `ck release` - drop a claim.
- `ck done` - mark a resource as finished (releases if held).
- `ck who` - query the holder of a resource.
- `ck ls` - list active jobs across all projects.
- `ck history` - list recently completed tasks.
- `ck agents` - list registered agents.
- `ck events` - show the audit log.
- `ck rm` - force-remove a job.
- `ck clear` - remove jobs.
- `ck prune` - manually prune idle agents.
