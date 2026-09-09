package providers

import (
	"context"
	"os"
	"sort"
	"strings"
	"time"
)

// WizardDefaultBaseModels returns model IDs for the provider setup wizard when the user
// chose the official default API base. It uses environment credentials only (not viper),
// so it works before the wizard applies session config.
func WizardDefaultBaseModels(ctx context.Context, provider string) []string {
	return boundedModelList(ctx, func(ctx context.Context) []string {
		return wizardDefaultBaseModels(ctx, provider)
	})
}

func wizardDefaultBaseModels(ctx context.Context, provider string) []string {
	provider = strings.ToLower(strings.TrimSpace(provider))

	switch provider {
	case "openai":
		k := strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
		if k == "" {
			return nil
		}
		ids, err := FetchOpenAICompatModelsList(ctx, "https://api.openai.com/v1/models", k)
		if err != nil || len(ids) == 0 {
			return nil
		}
		sort.Strings(ids)
		return filterLikelyChatModels(dedupeSorted(ids))
	case "gemini":
		k := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
		if k == "" {
			k = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
		}
		if k == "" {
			return nil
		}
		ids, err := FetchGeminiGenerateContentModels(ctx, k)
		if err != nil || len(ids) == 0 {
			return nil
		}
		sort.Strings(ids)
		return dedupeSorted(ids)
	case "github":
		ids := append([]string(nil), StaticChatModelIDs("github")...)
		sort.Strings(ids)
		return ids
	case "openrouter":
		k := strings.TrimSpace(os.Getenv("OPENROUTER_KEY"))
		if k == "" {
			k = strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY"))
		}
		if k == "" {
			return nil
		}
		filter := strings.TrimSpace(strings.ToLower(os.Getenv("OPENROUTER_PROVIDER")))
		ids, err := FetchOpenRouterChatModelIDs(ctx, k, filter)
		if err != nil || len(ids) == 0 {
			return nil
		}
		sort.Strings(ids)
		return dedupeSorted(ids)
	default:
		return nil
	}
}

// WizardGitHubModelsAtBase lists model IDs from the GitHub Models OpenAI-compatible API at
// baseURL (non-empty), using GITHUB_TOKEN or GITHUB_PAT from the environment only.
// Returns nil on missing token, request error, or empty response (caller falls back to manual model entry).
func WizardGitHubModelsAtBase(ctx context.Context, baseURL string) []string {
	return boundedModelList(ctx, func(ctx context.Context) []string {
		return wizardGitHubModelsAtBase(ctx, baseURL)
	})
}

func wizardGitHubModelsAtBase(ctx context.Context, baseURL string) []string {
	base := strings.TrimSpace(baseURL)
	if base == "" {
		return nil
	}
	tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("GITHUB_PAT"))
	}
	if tok == "" {
		return nil
	}
	listURL := strings.TrimRight(base, "/") + "/models"
	ids, err := FetchOpenAICompatModelsList(ctx, listURL, tok)
	if err != nil || len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	return dedupeSorted(ids)
}

// wizardModelListTimeout bounds one model-listing step in the setup wizard.
const wizardModelListTimeout = 12 * time.Second

// boundedModelList runs fn under a deadline and gives up on it when the deadline
// passes, even if fn is still blocked inside a provider SDK that does not honour
// context cancellation (the OpenRouter SDK does not, and left the wizard — and
// `go test ./...` — hanging on a live HTTP read). fn keeps running until its own
// transport gives up; its result is discarded. The wizard is interactive, so a
// slow listing must fall back to manual model entry rather than freeze the prompt.
func boundedModelList(ctx context.Context, fn func(context.Context) []string) []string {
	ctx, cancel := context.WithTimeout(ctx, wizardModelListTimeout)
	defer cancel()
	done := make(chan []string, 1) // buffered so the goroutine never blocks on a give-up
	go func() { done <- fn(ctx) }()
	select {
	case ids := <-done:
		return ids
	case <-ctx.Done():
		return nil
	}
}
