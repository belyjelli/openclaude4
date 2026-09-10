package config

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

// SkillDirs returns directories to scan for skills (see [github.com/gitlawb/openclaude4/internal/skills]).
// Order: config skills.dirs, OPENCLAUDE_SKILLS_DIRS (comma-separated), then default ./.openclaude/skills
// and ~/.local/share/openclaude/skills when those paths exist (defaults are skipped if missing).
func SkillDirs() []string {
	var out []string
	if v := viper.GetStringSlice("skills.dirs"); len(v) > 0 {
		for _, p := range v {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
	}
	if e := strings.TrimSpace(os.Getenv("OPENCLAUDE_SKILLS_DIRS")); e != "" {
		for _, p := range strings.Split(e, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
	}
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	if cwd != "" {
		def := filepath.Join(cwd, ".openclaude", "skills")
		if dirExists(def) {
			out = append(out, def)
		}
	}
	if home != "" {
		def := filepath.Join(home, ".local", "share", "openclaude", "skills")
		if dirExists(def) {
			out = append(out, def)
		}
	}
	return dedupeStrPreserveOrder(out)
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func dedupeStrPreserveOrder(in []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// SkillHooksEnabled reports whether hooks declared by a SKILL.md may be
// registered. Default false.
//
// Skills are loaded from ./.openclaude/skills among other places, so a
// repository you cloned can ship one. Its hooks run on PreToolUse — a shell
// command before every tool call, inheriting this process's environment — with
// no prompt. That is a reasonable thing to opt into for your own skills and not
// something to grant a directory by default.
func SkillHooksEnabled() bool {
	if v := strings.TrimSpace(os.Getenv("OPENCLAUDE_SKILL_HOOKS")); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			return true
		default:
			return false
		}
	}
	return viper.GetBool("skills.allowHooks")
}
