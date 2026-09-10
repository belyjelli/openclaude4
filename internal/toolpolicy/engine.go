package toolpolicy

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gitlawb/openclaude4/internal/bashv2/parse"
	"github.com/gitlawb/openclaude4/internal/core"
	"github.com/gitlawb/openclaude4/internal/tools"
)

// Engine evaluates v3-style permission strings against a tool call.
type Engine struct {
	allow []string
	deny  []string
}

// NewEngine returns a policy engine with merged allow/deny lists (copied).
func NewEngine(allow, deny []string) *Engine {
	a := append([]string(nil), allow...)
	d := append([]string(nil), deny...)
	return &Engine{allow: a, deny: d}
}

// AppendAllow adds runtime allow rules (e.g. from UI); not persisted until [SessionStore.Append].
func (e *Engine) AppendAllow(rules []string) {
	for _, r := range rules {
		r = strings.TrimSpace(r)
		if r != "" {
			e.allow = append(e.allow, r)
		}
	}
}

// Eval returns a decided outcome, decided=true if policy resolves without user confirm, and a reason tag.
func (e *Engine) Eval(toolName string, args map[string]any) (out core.PermissionOutcome, decided bool, reason string) {
	if e == nil {
		return core.PermissionOutcome{}, false, ""
	}
	for _, rule := range e.deny {
		if matchRule(rule, toolName, args, matchForDeny) {
			return core.DenyPermission(""), true, "policy_deny"
		}
	}
	for _, rule := range e.allow {
		if matchRule(rule, toolName, args, matchForAllow) {
			return core.AllowPermission(), true, "policy_allow"
		}
	}
	return core.PermissionOutcome{}, false, ""
}

// matchMode distinguishes the two directions a rule is evaluated in. They are
// not symmetric: an allow must hold for the whole command, while a deny needs
// only one part of it to match.
type matchMode int

const (
	matchForAllow matchMode = iota
	matchForDeny
)

// splitRule splits "Tool(inner)" into its parts. hasArgs is false for a bare
// tool name such as "Task". ok is false for a rule that cannot be parsed.
func splitRule(rule string) (name, inner string, hasArgs, ok bool) {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return "", "", false, false
	}
	i := strings.IndexByte(rule, '(')
	if i < 0 {
		return rule, "", false, true
	}
	if !strings.HasSuffix(rule, ")") {
		return "", "", false, false
	}
	name = strings.TrimSpace(rule[:i])
	inner = strings.TrimSpace(rule[i+1 : len(rule)-1])
	return name, inner, true, name != ""
}

func matchRule(rule, toolName string, args map[string]any, mode matchMode) bool {
	name, inner, hasArgs, ok := splitRule(rule)
	if !ok {
		// Unparseable. ValidateRules reports these at startup so they are not
		// silently inert; here the only safe answer is "no match".
		return false
	}
	if !strings.EqualFold(name, toolName) {
		return false
	}
	if !hasArgs {
		return true // whole-tool rule, e.g. "Task" or "mcp_github__create_pull_request"
	}
	switch {
	case strings.EqualFold(name, "Bash"):
		return matchBashInner(inner, args, mode)
	case strings.EqualFold(name, "FileWrite"), strings.EqualFold(name, "FileEdit"):
		return matchFilePath(inner, args)
	default:
		// An argument form for a tool that has no argument matcher. Fail closed
		// in both directions: never grant, and let a deny cover the whole tool
		// rather than protecting nothing.
		return mode == matchForDeny
	}
}

func matchFilePath(inner string, args map[string]any) bool {
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return false
	}
	p := argString(args, "file_path")
	if p == "" {
		return false
	}
	return matchPathPattern(inner, p)
}

// normalizePathForMatch cleans a path so the same file cannot be spelled two
// ways to dodge a rule (".env" vs "./.env" vs "sub/../.env").
//
// It cannot reconcile an absolute path against a relative rule, since the
// workspace root is not known here; write rules are matched on the path as the
// model supplied it. Prefer relative rules, and rely on the workspace boundary
// (internal/fsguard) rather than deny rules for containment.
func normalizePathForMatch(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(filepath.FromSlash(p)))
}

func matchPathPattern(pattern, path string) bool {
	path = normalizePathForMatch(path)
	if path == "" {
		return false
	}
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	star := strings.HasSuffix(pattern, "*")
	pattern = strings.TrimSuffix(pattern, "*")
	// Clean drops a trailing separator, but "docs/" must not match "docs-other".
	dirOnly := strings.HasSuffix(pattern, "/") || strings.HasSuffix(pattern, string(filepath.Separator))
	pattern = normalizePathForMatch(pattern)
	if pattern == "" || pattern == "." {
		return star // a bare "*" matches every path
	}
	if dirOnly {
		pattern += "/"
	}
	if star {
		return strings.HasPrefix(path, pattern)
	}
	return path == pattern || strings.HasPrefix(path, pattern+"/")
}

// policySegments splits a shell command into the parts a prefix rule has to
// hold for: the `;`, `&&` and `||` units, then each stage of a pipeline.
// analyzable is false when the command contains a substitution, whose contents
// run but cannot be checked by matching text.
func policySegments(cmd string) (segments []string, analyzable bool) {
	analyzable = !strings.Contains(cmd, "$(") && !strings.Contains(cmd, "`")
	units, err := parse.SplitUnits(cmd)
	if err != nil || len(units) == 0 {
		return nil, false
	}
	for _, u := range units {
		for _, stage := range strings.Split(u, "|") {
			if s := strings.TrimSpace(stage); s != "" {
				segments = append(segments, s)
			}
		}
	}
	return segments, analyzable
}

// matchBashInner matches a Bash(...) rule body against the command.
//
// A prefix rule such as Bash(git:*) must hold for every segment of the command,
// not just its first word: "git status && rm -rf ~" is not a git command. For a
// deny rule the opposite applies — one matching segment is enough.
func matchBashInner(inner string, args map[string]any, mode matchMode) bool {
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return false
	}
	cmd := strings.TrimSpace(argString(args, "command"))
	if cmd == "" {
		return false
	}

	prefix, isPrefixRule := bashRulePrefix(inner)
	if !isPrefixRule {
		// Exact rule: compare against the whole command, so nothing can be
		// appended to it.
		return strings.EqualFold(cmd, inner)
	}

	segments, analyzable := policySegments(cmd)
	if len(segments) == 0 {
		return false
	}
	if mode == matchForDeny {
		for _, seg := range segments {
			if segmentHasPrefix(seg, prefix) {
				return true
			}
		}
		return false
	}
	if !analyzable {
		return false // a substitution can run anything; never auto-approve it
	}
	for _, seg := range segments {
		if !segmentHasPrefix(seg, prefix) {
			return false
		}
	}
	return true
}

// bashRulePrefix returns the command prefix a rule constrains, for the two
// wildcard spellings "git:*" and "git*".
func bashRulePrefix(inner string) (string, bool) {
	if strings.HasSuffix(inner, ":*") {
		p := strings.TrimSpace(strings.TrimSuffix(inner, ":*"))
		return p, p != ""
	}
	if strings.HasSuffix(inner, "*") {
		p := strings.TrimSpace(strings.TrimSuffix(inner, "*"))
		return p, p != ""
	}
	return "", false
}

// segmentHasPrefix reports whether one command segment is covered by prefix,
// ignoring any leading environment assignments (FOO=bar git status).
func segmentHasPrefix(segment, prefix string) bool {
	fields := strings.Fields(strings.TrimLeft(segment, "("))
	for len(fields) > 0 && strings.Contains(fields[0], "=") && !strings.HasPrefix(fields[0], "=") {
		fields = fields[1:] // env assignment, not the command being run
	}
	if len(fields) == 0 {
		return false
	}
	if strings.EqualFold(fields[0], prefix) {
		return true
	}
	// Multi-word prefixes such as "git commit".
	return strings.HasPrefix(strings.ToLower(strings.Join(fields, " ")), strings.ToLower(prefix)+" ")
}

func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key]
	if !ok {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

// ReportInvalidRules writes one warning per rule that can never match. Rules
// live in user-edited config, so a typo has to be visible: a mistyped deny rule
// otherwise leaves the tool it was meant to protect wide open, silently.
// Warnings are emitted once per process.
func ReportInvalidRules(w io.Writer, allow, deny []string) {
	reportOnce.Do(func() {
		errs := append(ValidateRules("allow", allow), ValidateRules("deny", deny)...)
		for _, err := range errs {
			_, _ = fmt.Fprintf(w, "warning: %v\n", err)
		}
	})
}

var reportOnce sync.Once

// ValidateRules returns one error per rule that can never match, so a typo in a
// deny rule is reported at startup instead of silently leaving a tool
// unprotected.
func ValidateRules(kind string, rules []string) []error {
	var errs []error
	for _, rule := range rules {
		if strings.TrimSpace(rule) == "" {
			continue
		}
		name, inner, hasArgs, ok := splitRule(rule)
		if !ok {
			errs = append(errs, fmt.Errorf("permissions.%s: %q is not a valid rule (expected \"Tool\" or \"Tool(argument)\")", kind, rule))
			continue
		}
		if !hasArgs {
			continue
		}
		switch {
		case strings.EqualFold(name, "Bash"),
			strings.EqualFold(name, "FileWrite"),
			strings.EqualFold(name, "FileEdit"):
			if inner == "" {
				errs = append(errs, fmt.Errorf("permissions.%s: %q has an empty argument", kind, rule))
			}
		default:
			errs = append(errs, fmt.Errorf(
				"permissions.%s: %q takes an argument, but only Bash, FileWrite and FileEdit support one; use %q to cover the whole tool",
				kind, rule, name))
		}
	}
	return errs
}

// SuggestedAllowRule returns a default allow string for UI prefill (best effort).
func SuggestedAllowRule(toolName string, args map[string]any) string {
	switch {
	case strings.EqualFold(toolName, "Bash"):
		cmd := argString(args, "command")
		fields := strings.Fields(cmd)
		if len(fields) > 0 {
			return "Bash(" + fields[0] + ":*)"
		}
		return "Bash"
	case strings.EqualFold(toolName, "FileWrite"), strings.EqualFold(toolName, "FileEdit"):
		p := argString(args, "file_path")
		if p == "" {
			return toolName
		}
		return toolName + "(" + p + "*)"
	default:
		return strings.TrimSpace(toolName)
	}
}

// BashDestructiveHint returns a one-line warning for obviously risky shell patterns, or "".
func BashDestructiveHint(command string) string {
	cmd := strings.TrimSpace(strings.ToLower(command))
	if cmd == "" {
		return ""
	}
	patterns := []struct {
		substr, hint string
	}{
		{"rm -rf", "Warning: recursive delete (rm -rf)."},
		{"rm -r ", "Warning: recursive delete."},
		{"mkfs", "Warning: disk format (mkfs)."},
		{"dd if=", "Warning: block-level copy (dd) can destroy data."},
		{"shred ", "Warning: shredding overwrites files."},
		{"> /dev/", "Warning: writing to a device special file."},
		{"git push --force", "Warning: force push can overwrite remote history."},
		{"git push -f", "Warning: force push can overwrite remote history."},
		{"curl ", "Warning: curl may exfiltrate data or run untrusted payloads if piped to shell."},
		{"wget ", "Warning: wget may fetch and execute untrusted content if piped to shell."},
		{"chmod -R", "Warning: broad permission changes."},
		{"chown -R", "Warning: broad ownership changes."},
		{"sudo ", "Warning: elevated privileges."},
		{"curl|sh", "Warning: piping curl to shell is high risk."},
		{"curl | sh", "Warning: piping curl to shell is high risk."},
		{"wget|sh", "Warning: piping wget to shell is high risk."},
	}
	for _, p := range patterns {
		if strings.Contains(cmd, p.substr) {
			return p.hint
		}
	}
	// Reuse read-only classifier inverse signal: if not read-only allowlisted, nudge for shell metacharacters
	if strings.ContainsAny(cmd, "|&;`$()<>") && !tools.IsBashReadOnlyNoConfirm(command) {
		return "Warning: command uses shell metacharacters; review carefully."
	}
	return ""
}
