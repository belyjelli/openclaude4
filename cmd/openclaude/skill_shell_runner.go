package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gitlawb/openclaude4/internal/bashv2"
	"github.com/gitlawb/openclaude4/internal/fsguard"
	"github.com/gitlawb/openclaude4/internal/tools"
)

// bashV2SkillShell runs the shell snippets embedded in a SKILL.md body through
// the same bashv2 pipeline as the Bash tool: validation chain, workspace
// confinement, timeout, and the session's permission policy. A SKILL.md is a
// file on disk that the user may not have written, and its snippets are expanded
// with the user's own arguments substituted in, so they cannot run unchecked.
type bashV2SkillShell struct{}

func (bashV2SkillShell) RunShell(ctx context.Context, command, cwd string) (string, error) {
	sess := bashv2.FromContext(ctx)
	if sess == nil {
		return "", fmt.Errorf("skill shell requires a bash session on the context (internal wiring error)")
	}
	root, err := tools.ResolveUnderWorkdir(ctx, ".")
	if err != nil {
		return "", err
	}

	args := map[string]any{"command": command}
	// Skills installed outside the workspace (~/.local/share/openclaude/skills)
	// have a directory bashv2 will not accept as a cwd; those run at the
	// workspace root instead. The expanded body still names the skill directory,
	// so a snippet that needs it can reference it explicitly.
	if rel, ok := relInsideWorkspace(root, cwd); ok {
		args["cwd"] = rel
	}

	switch gr := sess.Gate(ctx, root, args); gr.Phase {
	case bashv2.PhaseDeny:
		msg := strings.TrimSpace(gr.Message)
		if msg == "" {
			msg = "rejected by validation or policy"
		}
		return "", fmt.Errorf("skill shell command blocked (%s): %s", gr.Reason, msg)
	case bashv2.PhaseAsk:
		// There is no permission prompt on the slash-command expansion path, and
		// silently running would reinstate the gap this gate exists to close.
		return "", fmt.Errorf(
			"skill shell command needs confirmation and cannot prompt here: %q\n"+
				"Add an allow rule for it in permissions config, or run it yourself and pass the result as an argument",
			firstLine(command))
	}

	return sess.Execute(ctx, bashv2.ExecuteInput{Args: args, Workspace: root})
}

// relInsideWorkspace returns dir relative to root when it resolves inside the
// workspace, and false when it does not (or is the root itself).
func relInsideWorkspace(root, dir string) (string, bool) {
	dir = strings.TrimSpace(dir)
	if dir == "" || dir == "." {
		return "", false
	}
	abs, err := fsguard.ResolveUnder(root, dir, dir)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "." {
		return "", false
	}
	return rel, true
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i]) + " …"
	}
	return s
}
