package providerwizard

import "testing"

// isolateEnv clears the provider variables the config layer binds, so a
// developer's own exported settings cannot change what these tests assert.
// t.Setenv marks the test non-parallel, which is required anyway: viper is
// process-global.
func isolateEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"OPENCLAUDE_PROVIDER",
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_MODEL",
		"OPENROUTER_KEY", "OPENROUTER_API_KEY", "OPENROUTER_BASE_URL",
		"OPENROUTER_MODEL", "OPENROUTER_PROVIDER",
		"GEMINI_API_KEY", "GEMINI_BASE_URL", "GEMINI_MODEL", "GOOGLE_API_KEY",
		"GITHUB_TOKEN", "GITHUB_PAT", "GITHUB_BASE_URL", "GITHUB_MODEL",
		"OLLAMA_HOST", "OLLAMA_MODEL",
	} {
		t.Setenv(k, "")
	}
}
