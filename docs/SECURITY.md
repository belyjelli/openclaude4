# Security notes (OpenClaude v4)

This document summarizes how the Go CLI limits filesystem and shell access today. It is **not** a full threat model.

## Workspace boundary

File tools (`FileRead`, `FileWrite`, `FileEdit`) and directory-scoped tools (`Grep` search path, `Glob` root) resolve paths against a **workspace root**: the process working directory at startup, unless overridden via context (tests use an explicit root).

- Relative paths are interpreted under that root.
- Absolute paths are allowed only if they still lie **inside** the same root after resolution; otherwise the call fails with an error that mentions escaping the workspace.
- Logic lives in `internal/fsguard` (`ResolveRoot` / `ResolveUnder`), reached through `internal/tools/paths.go` (`resolveUnderWorkdir`). Regression tests are in `internal/tools/workspace_boundary_test.go` and `internal/tools/symlink_boundary_test.go`.

**Symlinks:** both the root and the target are passed through `filepath.EvalSymlinks` before the containment check, so a symlink *inside* the workspace that points **outside** it is rejected for reads and writes. Components that do not exist yet (a file being created) are kept literal and re-checked, and `FileWrite` / `FileEdit` open with `O_NOFOLLOW`, so a **dangling** symlink pointing outside the workspace is refused rather than followed. The same resolution guards the `cwd` argument of `Bash` (`internal/bashv2`) and the client-supplied `working_directory` on the gRPC API.

## Dangerous tools

`Bash`, `FileWrite`, and `FileEdit` are marked dangerous. The stdin REPL prompts for confirmation unless `OPENCLAUDE_AUTO_APPROVE_TOOLS` is set to `1` or `true` (development convenience only).

**Policy rules (`permissions.allow` / `permissions.deny` in config):** OpenClaude v4 evaluates these v3-style strings before showing a prompt. **Deny** rules take precedence over **allow**. Examples: `Bash(git:*)`, `FileWrite(docs/*)`, whole-tool `Task`, or an MCP OpenAI tool name such as `mcp_github__create_pull_request`. See [CONFIG.md](./CONFIG.md).

How rules match (`internal/toolpolicy`):

- A **`Bash(prefix:*)` allow rule must hold for every part of the command** — each `;`, `&&`, `||` unit and each pipeline stage. `Bash(git:*)` allows `git status && git diff` but **not** `git status && rm -rf ~`. A command containing a substitution (`$(…)`, backticks) is never auto-approved, because its contents run but cannot be checked by matching text.
- A **`Bash(...)` deny rule matches if *any* part matches** — the mirror of the allow rule.
- A `Bash(...)` rule with no wildcard matches the **whole command** exactly.
- **Deny rules are not a containment boundary.** They match on text, so they stop honest mistakes and known-bad shapes, not a determined attempt at evasion (`$(echo rm) -rf`). Containment comes from the workspace boundary and the validation chain, with *ask* as the default for anything not explicitly allowed.
- File rules normalize the path before comparing, so `.env`, `./.env` and `sub/../.env` are the same file to a rule. A rule cannot reconcile an **absolute** path against a **relative** rule (the workspace root is not known at match time) — prefer relative rules.
- Rule names are case-insensitive and tolerate a space before `(`. A rule that can never match — a malformed one, or an argument form for a tool with no argument matcher such as `Grep(x)` — is **reported as a warning at startup** rather than silently ignored. At match time such rules fail closed: they never grant, and a deny falls back to covering the whole tool.

**Session-local rules:** When session persistence is enabled, extra allow lines the user adds from the TUI or REPL are appended to `<session_id>_permissions.local.yaml` next to the session JSON under your session directory (same parent dir as the transcript file). They are merged on startup with global `permissions.allow`.

Shell commands run with a **timeout** and workspace-oriented working directory; they are still **full shell** invocations—users should not auto-approve in untrusted environments.

**Bash timeouts (`internal/tools/bash.go`):** default **120 seconds** per invocation; the model may pass `timeout_seconds` (capped by `bashv2.maxTimeoutSeconds`, **600** by default). The timer is a `context.WithTimeout` inside `bashv2.Session.Execute`. There is **no** extra OpenClaude rate limit on how often `Bash` may run; only the per-call timeout and the agent iteration cap below apply.

**Skill-declared hooks:** a `SKILL.md` may declare `hooks` that run shell commands on `UserPromptSubmit` / `PreToolUse` / `PostToolUse`. Because skills load from `./.openclaude/skills`, a repository you cloned can ship one, and its hooks would run before every tool call with this process's environment and no prompt. They are therefore **not registered unless you opt in** with `skills.allowHooks: true` or `OPENCLAUDE_SKILL_HOOKS=1`; the skill still runs, and a note says which hooks were skipped. When enabled, hook commands go through the same static validation chain as the `Bash` tool, are bounded by a **30 second** timeout, and are killed as a process group so a hook cannot leave work running behind it.

**Skill shell snippets:** the ``` ```! ``` blocks and ``` !`cmd` ``` spans in a `SKILL.md` body run through the **same** `bashv2` gate as the `Bash` tool (validation chain, workspace confinement, timeout, permission policy). A snippet whose gate outcome is *ask* is refused rather than run, because the slash-command expansion path has no permission prompt. Note that skill arguments are substituted **before** the snippet runs, so a skill that interpolates `$ARGUMENTS` into a shell span passes user text to the shell.

**MCP tools** (from `mcp.servers` in config) run inside **separate child processes** you configure. They are **not** sandboxed by OpenClaude’s workspace rules unless the server enforces that. With `approval: ask` (default), each MCP tool invocation uses the same confirmation path as other dangerous tools; `always` / `never` skip that prompt—only use those for servers you trust.

The **`Task`** tool starts a **nested agent loop** with the same provider and tools (including MCP); the child registry **drops `Task`** so the sub-agent cannot recurse. It uses the same confirm hook as other dangerous tools, does **not** stream sub-agent text to the terminal (only the final summary returns to the parent turn), and is **dangerous**—avoid `OPENCLAUDE_AUTO_APPROVE_TOOLS` with untrusted configs.

## Network

`WebSearch`, `WebFetch`, optional **`SpiderScrape`** (external [`spider` CLI](https://github.com/spider-rs/spider) on `PATH` — **not** Firecrawl), and LLM providers perform outbound HTTP(S). Use API keys and base URLs you trust.

### Built-in HTTP tool (`WebSearch`)

Implemented in `internal/tools/web_search.go`:

- **DuckDuckGo instant answers:** **15 seconds** per request to `https://api.duckduckgo.com/`; **1 MiB** body cap; related-topic lines stop around **8000** bytes.

OpenClaude does **not** add an application-level request rate limit for `WebSearch`; remote services may still throttle by IP or policy.

### Built-in HTTP tool (`WebFetch`)

Implemented in `internal/tools/web_fetch.go`:

- **HTTP client timeout:** **20 seconds** per request (including redirects).
- **Redirects:** at most **5**; each redirect target is validated the same way as the original URL.
- **Allowed URLs:** **http** and **https** only; URLs with embedded **userinfo** (credentials) are rejected.
- **SSRF mitigation:** **localhost** hostnames and **loopback / private / link-local / unspecified / multicast / CGNAT (100.64.0.0/10)** IP addresses are rejected, along with the `169.254.169.254` metadata address — both at URL-validation time (including for every address a hostname resolves to) and again in the transport's `Dialer.Control` hook, which runs after DNS resolution and immediately before connect. The second check is what closes **DNS rebinding**: a host that answers with a public address for the validation lookup and a private one for the dial fails at connect. Exotic encodings and future address semantics may still warrant caution.
- **Response body read cap:** **2 MiB** (`io.LimitReader`); larger bodies return an error.
- **Text extraction:** **HTML** (and XHTML content types, or HTML-like sniff) is parsed with `golang.org/x/net/html` and reduced to plain text (script/style/svg/template subtrees skipped). Non-HTML bodies must be **valid UTF-8** (JSON, plain text, etc.).
- **Output cap:** extracted text is truncated to **`max_chars`** (default **80000**, maximum **200000**) with a trailing notice.

OpenClaude does **not** add an application-level request rate limit for `WebFetch`.

OpenClaude v4 does **not** integrate **Firecrawl** (no `FIRECRAWL_API_KEY`). For richer scrape than this direct-HTTP path, use optional **`SpiderScrape`** with a local **`spider`** binary.

### Optional subprocess tool (`SpiderScrape`)

Implemented in `internal/tools/spider_scrape.go`. The tool is **registered only** when `spider` is found on `PATH` (typically [spider-rs `spider_cli`](https://github.com/spider-rs/spider): `cargo install spider_cli`).

- **Invocation:** `spider --url <url> --return-format <fmt> scrape --output-html` with context timeout **60 seconds**.
- **URL policy:** the same as `WebFetch` via shared [`ValidateFetchURL`](../internal/tools/web_fetch.go) (http/https, no userinfo, localhost / private / link-local / metadata IP rules and DNS checks).
- **Output:** combined stdout must be valid UTF-8; truncated to **`max_chars`** (default **80000**, max **200000**).
- **Trust:** the `spider` binary is a separate program; only use versions you trust. It performs its own HTTP(S) and may ignore OpenClaude’s limits beyond the wall-clock timeout above.

### LLM provider HTTP (`openaicomp` / go-openai)

Chat streaming uses `github.com/sashabaranov/go-openai` with `sdk.DefaultConfig` (`internal/providers/openaicomp/client.go`). The library’s default `HTTPClient` is `&http.Client{}` with **no** `Timeout` field set, so OpenClaude does **not** currently impose a fixed wall-clock HTTP timeout on completions—calls end when the stream finishes, the remote closes, an error occurs, or the process exits (root command `context` from Cobra, typically no deadline). Combine with the agent iteration limit so a single user line cannot loop tools forever (see below).

### `openclaude doctor` reachability

`internal/providers/ping.go` uses **`pingHTTP`**: **`http.Client{Timeout: 3 * time.Second}`** for quick GETs (e.g. Ollama `/api/tags`, Gemini models list). This is **only** for the doctor banner, not for chat completions.

### Agent and `Task` iteration caps (not HTTP, but bounds work per user line)

- **Main agent** (`internal/core/agent.go`): at most **24** model↔tool rounds per user message (`core.DefaultMaxIterations`), unless `Agent.MaxIterations` is set positive.
- **`Task` sub-agent** (`internal/core/task_tool.go`): default **12** rounds; `max_iterations` applies only when it is a positive number **strictly below 1000**, then is **capped at 24** (`core.DefaultMaxIterations`). Values **≥ 1000** leave the default **12** in effect.

When the main agent hits its iteration cap:

1. **Transcript rollback** — Messages added during that failed turn (user line plus assistant/tool rounds) are removed from the in-memory/API transcript so the session is not left half-finished (`runUserTurnWithUserMessage` uses a `turnStart` snapshot).
2. **Typed error** — Callers receive `*core.IterationLimitError` (message still reads `agent: exceeded N tool iterations`). Stream failures mid-turn use the same rollback to `turnStart`.
3. **Interactive recovery (CLI)** — **TUI** (`--tui`): a **Tool iteration limit** dialog lists tools (see `internal/tui/tool_pick.go`); you **uncheck** tools until at most **N** remain enabled, where **N** is the agent’s iteration cap for that run (same **N** as in the error). **Enter** retries via `RunUserTurnScoped` with only those tools; **Task** is not offered (scoped sub-registry always omits it). The retry suppresses a duplicate **KindUserMessage** kernel event (`Agent.SuppressNextUserMessageEvent`). **Plain REPL**: stderr prompts for comma-separated tool names to **keep** (`cmd/openclaude/chat.go`). If the cap is hit again, the dialog or prompt can repeat (nested limits use the current allow-list as the candidate filter via `tools.IterLimitPickCandidates`).
4. **gRPC / programmatic clients** — No server-side tool-picker UI; clients see the error and must implement their own retry or subset logic if desired.

### MCP tool calls

MCP tools use `session.CallTool(ctx, …)` with the same chat `context` (`internal/mcpclient/manager.go`). OpenClaude does **not** set a separate timeout or rate limit for MCP beyond that context and whatever the MCP SDK/server does.

## gRPC API (`openclaude serve`)

The server executes `Bash` and the file tools with the **privileges of the server process**, so reaching the port is equivalent to a shell on that host.

- **Listen address** defaults to **`127.0.0.1:50051`** (loopback only). `--listen` / `OPENCLAUDE_GRPC_ADDR` override it.
- **Authentication:** set **`OPENCLAUDE_GRPC_TOKEN`** and have clients send `authorization: Bearer <token>` metadata on every call. The check is constant-time and applies to unary and streaming methods (`internal/grpc/auth.go`).
- Binding a **non-loopback** address with **no token** is **refused** at startup; `--insecure-no-auth` overrides that for a deliberately isolated network.
- **Transport is plaintext.** There is no built-in TLS: for anything beyond loopback, front it with a TLS-terminating proxy or an SSH tunnel. A bearer token on a plaintext link is readable by anyone on the path.
- **`ChatRequest.working_directory`** is client-supplied and is confined under the server's workspace root (its process working directory) using the same symlink-resolving check as the file tools. A request naming a path outside that root fails with `InvalidArgument`.
- **`OPENCLAUDE_AUTO_APPROVE_TOOLS`** disables every permission prompt for the whole server. Do not combine it with a reachable listen address.

## On-disk sessions

The CLI saves chat transcripts as **JSON** under the session directory (default `~/.local/share/openclaude/sessions/`, or `session.dir` / `OPENCLAUDE_SESSION_DIR`). Files include **message text, tool arguments, and tool outputs** from the model loop — treat them as **sensitive** (credentials, file paths, code). Use `--no-session` or `OPENCLAUDE_NO_SESSION=true` to disable persistence. A `last_session_id` file records the last session written for `--resume`. See [CONFIG.md](./CONFIG.md#sessions-and-compaction).

## Transcript and log redaction

Kernel events delivered to [`Agent.OnEvent`](../internal/core/agent.go) (TUI, future session exports) pass through [`RedactEventForLog`](../internal/core/redact.go) so common secret shapes are replaced with `[REDACTED]` before handlers run. **API traffic to the model is unchanged**; only the observable/logged event copy is scrubbed. Dangerous-tool confirmation on the plain REPL prints JSON arguments via the same redaction helper.

Covered patterns include `Bearer` tokens, `Authorization:` header lines, well-known `*_API_KEY=…` env fragments, OpenAI- and Google-style key prefixes, JSON string fields whose names look like `api_key` / `access_token` / `password` / etc., tool-argument map keys with similar names (values fully redacted), and long base64-like runs (80+ characters) in free text. This is **heuristic**: novel encodings, short secrets, or unusual field names may still appear verbatim; long alphanumeric text can occasionally be over-redacted.

## Ongoing work

See [TODO.md](../TODO.md): dependency update policy, rate limits/timeouts documentation, and other quality items.
