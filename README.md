# OpenClaude v4

Greenfield rewrite of [OpenClaude](https://github.com/Gitlawb/openclaude) (v3 lives in **openclaude3**). This repository holds design docs and a **Go CLI** with multi-provider config (**OpenAI-compatible**, **Ollama**, **Gemini**, **OpenRouter**), v3 profile import, and Phase 1 tools.

## Build (Go)

Requires the Go version in `go.mod` (currently 1.26.1).

```bash
go build -ldflags "-X main.version=0.1.0 -X main.commit=$(git rev-parse --short HEAD 2>/dev/null || echo dev)" -o openclaude ./cmd/openclaude
```

### Run (OpenAI-compatible)

```bash
export OPENAI_API_KEY=...
./openclaude
```

### Run (local Ollama)

```bash
export OPENCLAUDE_PROVIDER=ollama
export OLLAMA_MODEL=llama3.2   # optional
./openclaude
```

### Run (Gemini, OpenAI-compatible API)

```bash
export OPENCLAUDE_PROVIDER=gemini
export GEMINI_API_KEY=...   # or GOOGLE_API_KEY
./openclaude
```

### Run (OpenRouter)

```bash
export OPENCLAUDE_PROVIDER=openrouter
export OPENROUTER_KEY=...   # or OPENROUTER_API_KEY
# optional: export OPENROUTER_MODEL=openai/gpt-4o-mini
./openclaude
```

Or keep `provider: openai` and set `OPENAI_BASE_URL=https://openrouter.ai/api/v1` with `OPENROUTER_KEY` if `OPENAI_API_KEY` is unset.

**CLI:** `./openclaude version`, `./openclaude doctor`, **`./openclaude mission run "<goal>" --done-when "<test>" --yes`** (goal-driven unattended runs with budgets, verification and resume; see [docs/MISSION.md](./docs/MISSION.md)), **`./openclaude mcp list`** / **`mcp doctor`** / **`mcp add`**, **`./openclaude serve`** (gRPC `openclaude.v4.AgentService`; see [internal/grpc/README.md](./internal/grpc/README.md)), `./openclaude --help`  
**Flags:** `--config`, `--provider`, `--model`, `--base-url`, `--print` / `-p` (one-shot script/CI; final reply on stdout), `--tui`, `--session`, `--resume`, `--list-sessions`, `--no-session`  
**Serve:** `--listen` or **`OPENCLAUDE_GRPC_ADDR`** (default `127.0.0.1:50051`, loopback only). The server runs Bash and the file tools with its own privileges, so a non-loopback address requires **`OPENCLAUDE_GRPC_TOKEN`** (clients send `authorization: Bearer <token>`) or the explicit `--insecure-no-auth` escape hatch.  
**In-session:** `/help`, `/doctor`, `/model`, `/provider` (incl. wizard + provider switch), `/mcp` (list, config, doctor, add hint), `/session`, `/resume`, `/btw`, `/context`, `/copy`, `/theme` (TUI), `/skills` and `/<skill>`, `/compact`, `/clear`, `/exit` — see [docs/SLASH_COMMANDS.md](./docs/SLASH_COMMANDS.md)  
**TUI:** `./openclaude --tui` or `OPENCLAUDE_TUI=1` — full-screen Bubble Tea UI (streaming transcript with optional markdown highlighting, tool call/result blocks, permission prompts). Kernel uses [`OnEvent`](./internal/core/event.go) only; model text is not duplicated to stdout.

### Install (release binaries)

Tagged releases (semver, e.g. `v0.1.0`) publish archives via [GoReleaser](./goreleaser.yml) to [GitHub Releases](https://github.com/gitlawb/openclaude4/releases). Download the archive for your OS/arch and verify `checksums.txt` when provided.

**Config layers:** v3 `.openclaude-profile.json` (cwd, then `$HOME`), then `openclaude.yaml` — see [docs/CONFIG.md](./docs/CONFIG.md) and [openclaude.example.yaml](./openclaude.example.yaml).

**Tools:** `FileRead`, `FileWrite`, `FileEdit`, `Bash`, `Grep`, `Glob`, `WebSearch` (DuckDuckGo), `WebFetch` (direct HTTP), optional **`ClaudeWorker`** when the [Claude Code CLI](https://claude.com/claude-code) (`claude`) is on `PATH` — delegates a whole sub-task to it and returns a summary plus a `session_id` to continue from (see [docs/CLAUDE_WORKER.md](./docs/CLAUDE_WORKER.md)), optional **`SpiderScrape`** when the [spider-rs](https://github.com/spider-rs/spider) `spider` CLI is on `PATH` (`cargo install spider_cli`) for richer local scrape — **no Firecrawl** in v4, **`Task`** (nested sub-agent loop), plus optional **MCP** tools from `mcp.servers` in config (`mcp_<server>__<tool>`). Workspace = process working directory (paths cannot escape it). Details: [docs/SECURITY.md](./docs/SECURITY.md) and [docs/CONFIG.md](./docs/CONFIG.md#mcp-servers).

**Dangerous tools** prompt on stderr unless `OPENCLAUDE_AUTO_APPROVE_TOOLS=1` or `true`.

## Documents

| Doc | Purpose |
|-----|---------|
| [docs/CONFIG.md](./docs/CONFIG.md) | Env, YAML, flags, precedence, v3 profile merge |
| [docs/SLASH_COMMANDS.md](./docs/SLASH_COMMANDS.md) | REPL `/` commands: v4 Go vs v3 TypeScript |
| [docs/PROVIDERS.md](./docs/PROVIDERS.md) | OpenAI / Ollama / Gemini — APIs, env, defaults |
| [docs/adr/0001-go-tooling-and-config.md](./docs/adr/0001-go-tooling-and-config.md) | ADR: Go version, releases, v3 config compatibility |
| [docs/SECURITY.md](./docs/SECURITY.md) | Workspace boundary, dangerous tools, caveats |
| [docs/OPENCLAUDE3_ARCHITECTURE_SUMMARY.md](./docs/OPENCLAUDE3_ARCHITECTURE_SUMMARY.md) | What v3 does today (baseline) |
| [docs/DESIGN.md](./docs/DESIGN.md) | Target architecture and principles for v4 |
| [docs/ROADMAP.md](./docs/ROADMAP.md) | Phased delivery plan |
| [docs/MIGRATION_V3.md](./docs/MIGRATION_V3.md) | Moving from v3 CLI — config, commands, gRPC |
| [docs/RELEASE_CHECKLIST.md](./docs/RELEASE_CHECKLIST.md) | Semver, GoReleaser, changelog, security pointer |
| [docs/PROTO_VERSIONING.md](./docs/PROTO_VERSIONING.md) | v3 vs v4 gRPC package and compatibility |
| [docs/VSCODE_EXTENSION.md](./docs/VSCODE_EXTENSION.md) | Future VS Code extension milestone (planning) |
| [TODO.md](./TODO.md) | Actionable checklist |
| [CONTRIBUTING.md](./CONTRIBUTING.md) | Build, test, lint, PR notes |
| [steps/step1.md](./steps/step1.md) | Go bootstrap notes + status |
| [steps/step2.md](./steps/step2.md) | Phase 1 tools + agent loop notes + status |

## Status

**Phase 4** — **TUI** ([`internal/tui`](./internal/tui/)): Bubble Tea + Lipgloss, **streaming + finished** assistant markdown (Goldmark + Chroma), tool panels + permission UI from kernel events; **`Task`** sub-agent streams through the same `OnEvent` path. **`--tui`** / **`OPENCLAUDE_TUI`**. Release install story: GoReleaser + GitHub Releases (see above).

**Phase 3 (complete for Go CLI roadmap)** — **MCP** stdio client ([`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk)), **`Task`** sub-agent tool, slash router (`/compact`, `/mcp`, …). Code: `internal/mcpclient`, `internal/core/task_tool.go`, `cmd/openclaude/slash.go`.

**Phase 2 (breadth slice done)** — v3 `.openclaude-profile.json` merge, `openclaude.yaml`, **`openai` / `ollama` / `gemini`**, explicit **codex** “not implemented” error, `doctor`, [docs/CONFIG.md](./docs/CONFIG.md). Tests: `internal/core/agent_test.go`, `internal/providers/openaicomp/client_test.go`, config profile tests.

**Phase 1** — Streaming tool loop — see [steps/step2.md](./steps/step2.md).

## License

See [LICENSE](./LICENSE) in this repository (same framing as [OpenClaude v3](https://github.com/Gitlawb/openclaude/blob/main/LICENSE): NOTICE on Anthropic-derived lineage + MIT for OpenClaude contributor modifications where legally permissible). Contributor practices: [CONTRIBUTING.md](./CONTRIBUTING.md).
