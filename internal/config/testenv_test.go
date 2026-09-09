package config

import "testing"

// providerEnvVars is every environment variable the config layer binds. Tests
// that assert on effective config must clear them, or a developer's own
// exported provider settings decide the result: OPENAI_MODEL alone is enough to
// make Model() return something other than the built-in default.
var providerEnvVars = []string{
	"OPENCLAUDE_PROVIDER",
	"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_MODEL",
	"OPENROUTER_KEY", "OPENROUTER_API_KEY", "OPENROUTER_BASE_URL",
	"OPENROUTER_MODEL", "OPENROUTER_PROVIDER",
	"GEMINI_API_KEY", "GEMINI_BASE_URL", "GEMINI_MODEL",
	"GOOGLE_API_KEY",
	"GITHUB_TOKEN", "GITHUB_PAT", "GITHUB_BASE_URL", "GITHUB_MODEL",
	"OLLAMA_HOST", "OLLAMA_MODEL",
	"OPENCLAUDE_AGENT_TASK_MODEL",
	"OPENCLAUDE_SESSION", "OPENCLAUDE_SESSION_DIR", "OPENCLAUDE_NO_SESSION",
	"OPENCLAUDE_RESUME",
	"OPENCLAUDE_SESSION_COMPACT_KEEP_MESSAGES",
	"OPENCLAUDE_SESSION_COMPACT_TOKEN_THRESHOLD",
	"OPENCLAUDE_SESSION_SUMMARIZE_OVER_THRESHOLD",
	"OPENCLAUDE_SKILLS_DIRS",
	"OPENCLAUDE_MCP_CONFIG",
	"OPENCLAUDE_TUI_BUSY_VERBOSE_TOKENS",
}

// isolateEnv clears every bound variable for the duration of the test. Call it
// before setting the variables the test is actually exercising. t.Setenv marks
// the test as non-parallel, which is what we want: viper is process-global.
func isolateEnv(t *testing.T) {
	t.Helper()
	for _, k := range providerEnvVars {
		t.Setenv(k, "")
	}
}
