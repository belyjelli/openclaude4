# ClaudeWorker — delegating to the Claude Code CLI

`ClaudeWorker` hands a whole sub-task to the [Claude Code CLI](https://claude.com/claude-code)
(`claude`), which plans it, edits files and runs commands in the workspace, and returns a
summary. It is registered automatically when `claude` is on `PATH`; `openclaude doctor` says
whether it was found.

## Why a worker and not a provider

`claude` is an **agent**, not a model endpoint. In `--print` mode it runs its own tool loop
and returns a finished result — it never emits `tool_calls` for OpenClaude to execute. Wiring
it in as a chat provider would mean paying for its agentic work and then discarding it to run
OpenClaude's own tools.

As a worker the division is clean:

- **OpenClaude** holds the goal, decides what to do next, and checks the result.
- **`claude`** does one increment of the work and keeps its own context.

That shape is what makes very long tasks practical. `claude` compacts its own transcript and
`--resume` keeps a session alive across hours, so the driving conversation never has to hold
a huge history. Pass the `session_id` from one result back into the next call to continue the
same line of work.

## Arguments

| Argument | Meaning |
| --- | --- |
| `prompt` (required) | The sub-task. Say what "done" means. |
| `session_id` | From a previous result — continues that work with its context intact. |
| `model` | Model for the worker; defaults to the CLI's own. |
| `allowed_tools` | Allow-list of the worker's tools (`Read`, `Edit`, `Bash`, …). |
| `read_only` | Runs with `--restricted`: no command- or code-running tools. Good for investigation. |
| `timeout_seconds` | Bound for one increment (default 1800, max 7200). |

## Safety

`ClaudeWorker` is a **dangerous** tool and goes through the same confirmation path as `Bash`.
This matters more than for other tools:

- The worker runs under **its own** permission settings, not OpenClaude's. OpenClaude's
  workspace boundary, validation chain and permission rules do **not** apply inside it.
- It is started with the OpenClaude workspace as its working directory, resolved through the
  same guard as every other tool (`internal/fsguard`), but nothing constrains it once running.
- It costs real money per call. The result reports turns, duration and cost when the CLI
  provides them.
- A timed-out increment kills the worker **and its descendants** as a process group, so a
  cancelled task does not leave build or test subprocesses running (`internal/procgroup`).

Use `read_only: true` when you only need investigation.

## Configuration

| Variable | Meaning |
| --- | --- |
| `OPENCLAUDE_CLAUDE_BIN` | Path to the `claude` executable, for non-standard installs or tests. |

## Implementation

- `internal/claudecli` — builds the argv, runs the process, parses the
  `--output-format json` envelope defensively (unknown fields stay in `Raw`; a non-JSON
  payload degrades to plain text rather than failing).
- `internal/tools/claude_worker.go` — the tool surface.
- Tests use a stand-in shell script via `OPENCLAUDE_CLAUDE_BIN`, so the suite never invokes
  the real CLI, needs no credentials and costs nothing.
