package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/gitlawb/openclaude4/internal/config"
	"github.com/gitlawb/openclaude4/internal/core"
	"github.com/gitlawb/openclaude4/internal/hooks"
	"github.com/gitlawb/openclaude4/internal/skills"
	sdk "github.com/sashabaranov/go-openai"
)

// handleUserSkillSlash runs v3-style /skill invocation: expand body, optional fork, or SlashSubmitUser for inline.
func handleUserSkillSlash(ctx context.Context, line string, fields []string, e skills.Entry, st chatState, out io.Writer) error {
	if e.DisableModelInvocation {
		_, _ = fmt.Fprintf(out, "Skill %q can only be invoked by the model (disable_model_invocation).\n", e.Name)
		return nil
	}
	rawTail := ""
	if len(fields) > 0 {
		rawTail = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), fields[0]))
	}
	sid := ""
	if st.persist != nil {
		sid = st.persist.store.ID
	}
	var runner skills.PromptShellRunner = bashV2SkillShell{}
	expanded, err := skills.FullExpand(ctx, e, rawTail, sid, runner)
	if err != nil {
		return err
	}
	if len(e.Hooks) > 0 && sid != "" {
		if config.SkillHooksEnabled() {
			if err := hooks.Default().RegisterFromSkill(sid, e.Dir, e.Hooks); err != nil {
				_, _ = fmt.Fprintf(out, "warning: skill %q hooks not registered: %v\n", e.Name, err)
			}
		} else {
			// Silently ignoring these would leave the user believing the skill is
			// fully active, so say what was skipped and how to allow it.
			_, _ = fmt.Fprintf(out,
				"note: skill %q declares hooks (shell commands run around every tool call); not registered.\n"+
					"      Enable with skills.allowHooks: true in openclaude.yaml, or OPENCLAUDE_SKILL_HOOKS=1.\n",
				e.Name)
		}
	}
	if strings.EqualFold(e.Context, "fork") {
		ag := st.resolveAgent()
		if ag == nil {
			return fmt.Errorf("forked skill requires an active agent (unavailable here)")
		}
		max := e.MaxForkIterations
		allow := skills.NormalizeAllowedToolList(e.AllowedTools)
		summary, err := core.RunSkillForked(ctx, ag, allow, expanded, max)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "(forked skill /%s completed)\n", e.Name)
		if st.messages != nil {
			*st.messages = append(*st.messages,
				sdk.ChatCompletionMessage{
					Role:    sdk.ChatMessageRoleUser,
					Content: fmt.Sprintf("(forked skill /%s)", e.Name),
				},
				sdk.ChatCompletionMessage{
					Role:    sdk.ChatMessageRoleAssistant,
					Content: summary,
				},
			)
			if st.persist != nil {
				st.persist.SaveOrWarn(out)
			}
		}
		return nil
	}
	allowNorm := skills.NormalizeAllowedToolList(e.AllowedTools)
	su := core.SlashSubmitUser{UserText: expanded}
	if len(allowNorm) > 0 {
		su.AllowTools = allowNorm
	}
	return su
}
