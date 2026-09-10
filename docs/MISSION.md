# Missions — working toward a goal across many turns

A chat turn ends when the model stops calling tools. A **mission** ends when its goal is
met, its budget runs out, or it stops making progress. That difference is the whole point:
a task that takes hours does not fit in one turn, one context window, or one uninterrupted
process.

```bash
openclaude mission run "port the parser to the new AST" \
  --done-when "go build ./... and go test ./... both exit zero" \
  --max-time 8h --max-steps 200 --yes

openclaude mission list
openclaude mission show <id>
openclaude mission resume <id> --yes
```

## The loop

Each step is:

1. **Work** — one increment, through the normal agent and its tools.
2. **Verify** — a *separate* call judges what happened against `--done-when`.
3. **Record** — the step, its verdict and the spend are written to disk.
4. **Decide** — continue, or stop with a reason.

Verification is a side call with a clean context, not a question inside the working
conversation. An agent asked mid-conversation whether it is finished tends to agree with
itself; asking separately, against a written completion test, is what keeps a long run
honest. It also costs a fraction of a full turn.

`--done-when` is **required**. Without a completion test there is nothing to verify, and a
long run drifts.

## Why it survives hours

| Concern | How it is handled |
| --- | --- |
| Process dies | Every step is written to disk before the next one starts (atomic temp+rename). `mission resume` picks up where it stopped. |
| Transient provider error | The step is retried with exponential backoff (3 attempts by default). Only repeated failure ends the run. |
| Stream failure mid-turn | The agent runs with `CheckpointOnError`, so the partial turn is **kept** and sealed rather than discarded. The tools already ran; their effects are on disk either way. |
| Context growth | The transcript carries recent work; the *mission* carries the history. Each instruction includes the goal, the completion test, a windowed progress log and the verifier's next step — not the whole conversation. |
| Agent gets stuck | Three steps in a row with no progress halts the run. This is the rule that catches an agent looping confidently on something it cannot do. |
| Runaway cost or time | `--max-steps` (default 200), `--max-time`, `--max-cost`. A mission with no explicit step budget still gets one. |
| Ctrl-C | The mission stays `running` and resumable; it is not marked failed. |

## Statuses

| Status | Meaning |
| --- | --- |
| `running` | Work may continue. An interrupted mission stays here. |
| `done` | Verification accepted the completion test as met. |
| `halted` | A stopping rule fired: budget, or repeated no-progress. |
| `failed` | Steps failed repeatedly and the loop could not continue. |

`mission resume` on a mission halted by a budget tells you which limit to raise.

## Safety

**A mission approves its own tool calls.** That is what `--yes` means, and it is required —
there is nobody at the keyboard to answer a prompt. Consequences worth being deliberate
about:

- `permissions.deny` rules **still apply**; everything not denied is auto-approved. Deny
  rules are text matching, not a sandbox — see [SECURITY.md](./SECURITY.md).
- The workspace boundary still holds: file tools cannot escape the workspace, including
  through symlinks, and `Bash` still goes through the validation chain.
- Everything else — network access, writes anywhere in the workspace, cost — is unattended
  for the whole run.

Run missions in a container or a scratch checkout. Set `--max-cost` and `--max-time` on the
first few runs of any new kind of goal, before trusting a long one.

## Writing a good `--done-when`

The verifier can only judge what the test describes. Prefer something checkable:

- Good: `go test ./... exits zero and internal/parser has no TODO comments`
- Good: `the /health endpoint returns 200 and docs/API.md documents every route`
- Weak: `the code is clean` — nothing to verify, so the run halts on no-progress or drifts

## Implementation

- `internal/mission/mission.go` — durable state, budgets, stopping rules, atomic store.
- `internal/mission/loop.go` — the runner, plus the agent-backed worker and verifier.
- `cmd/openclaude/mission.go` — the CLI.
- `core.Agent.CheckpointOnError` — keeps a partial turn instead of discarding it, sealing
  any dangling `tool_calls` so the transcript stays valid (`apialign.SealDanglingToolCalls`).
