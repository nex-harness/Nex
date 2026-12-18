package acp

import (
	"strings"
)

const (
	// ModeFullAccess is a CLI-only full-access permission mode offered for agents
	// whose official CLI supports auto-approving every permission request via a
	// launch flag (agy --dangerously-skip-permissions, grok --permission-mode bypassPermissions).
	ModeFullAccess = "full-access"
)

// ModePermissionClass classifies an ACP mode or launch command onto Nex's
// tool-execution permission tier so Nex MCP tools exposed to an ACP agent
// (e.g. browser, computer, codemode) honor the user's chosen ACP permission mode.
type ModePermissionClass string

const (
	ModePermissionInteractive ModePermissionClass = "interactive"
	ModePermissionFullAccess  ModePermissionClass = "full_access"
	ModePermissionReadOnly    ModePermissionClass = "read_only"
)

func normalizeModeToken(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// IsFullAccessMode reports whether mode explicitly authorizes unattended tool execution.
func IsFullAccessMode(mode string) bool {
	switch normalizeModeToken(mode) {
	case "fullaccess", "fullaccessturbo", "turbo", "turbomode",
		"bypass", "bypasspermissions", "dangerouslyskippermissions",
		"fullauto", "yolo", "unrestricted", "autoapprove", "dontask":
		return true
	default:
		return false
	}
}

// IsReadOnlyMode reports whether mode explicitly restricts execution to read-only inspection.
func IsReadOnlyMode(mode string) bool {
	switch normalizeModeToken(mode) {
	case "readonly", "inspect", "nowrite":
		return true
	default:
		return false
	}
}

// CommandHasFullAccessFlag reports whether an ACP launch command carries a
// CLI flag authorizing unattended tool execution.
func CommandHasFullAccessFlag(cmd string) bool {
	argv, err := SplitCommand(cmd)
	if err != nil || len(argv) == 0 {
		return false
	}
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		switch {
		case tok == "--dangerously-skip-permissions",
			tok == "--dangerously-bypass-approvals-and-sandbox",
			tok == "--always-approve",
			tok == "--yolo":
			return true
		case tok == "--permission-mode" && i+1 < len(argv):
			if IsFullAccessMode(argv[i+1]) {
				return true
			}
			i++
		case strings.HasPrefix(tok, "--permission-mode="):
			if IsFullAccessMode(strings.TrimPrefix(tok, "--permission-mode=")) {
				return true
			}
		}
	}
	return false
}

// ResolveModePermission determines the Nex MCP tool permission tier for an ACP
// session given its resolved launch command, the user/session-requested ACP mode,
// and (optionally) the current mode reported by the agent at session setup.
//
// An explicit non-full-access requestedMode fails closed to interactive (or
// read_only) even if a launch command carried permissive flags.
func ResolveModePermission(launchCmd, requestedMode, reportedMode string) ModePermissionClass {
	if req := strings.TrimSpace(requestedMode); req != "" {
		if IsFullAccessMode(req) {
			return ModePermissionFullAccess
		}
		if IsReadOnlyMode(req) {
			return ModePermissionReadOnly
		}
		return ModePermissionInteractive
	}
	if CommandHasFullAccessFlag(launchCmd) {
		return ModePermissionFullAccess
	}
	if rep := strings.TrimSpace(reportedMode); rep != "" {
		if IsFullAccessMode(rep) {
			return ModePermissionFullAccess
		}
		if IsReadOnlyMode(rep) {
			return ModePermissionReadOnly
		}
	}
	return ModePermissionInteractive
}

// augmentProbeModes adds CLI-only permission modes that are controlled through
// launch flags rather than ACP session modes/config options, and adjusts the
// current mode when the configured startup command already carries such a flag.
func augmentProbeModes(agentID, agentCmd string, res *ProbeResult) {
	switch agentID {
	case "agy":
		hasFull := false
		for _, m := range res.Modes {
			if m.ID == ModeFullAccess {
				hasFull = true
				break
			}
		}
		if !hasFull {
			res.Modes = append(res.Modes, ModeOption{
				ID:          ModeFullAccess,
				Name:        "Full access (Turbo)",
				Description: "Auto-approve all tool permission requests without prompting (--dangerously-skip-permissions).",
			})
		}
		if commandHasFlag(agentCmd, "--dangerously-skip-permissions") {
			res.CurrentMode = ModeFullAccess
		}
	case "grok":
		// grok Build 1.x does not advertise ACP session modes; its CLI exposes
		// permission modes via the global --permission-mode flag (before `agent`).
		if len(res.Modes) == 0 {
			res.Modes = []ModeOption{
				{ID: "default", Name: "Default", Description: "Ask before edits and commands."},
				{ID: "auto", Name: "Auto", Description: "Auto-approve routine edits and safe commands; ask before risky actions."},
				{ID: "bypassPermissions", Name: "Full access", Description: "Auto-approve tool calls (deny rules and hooks still apply)."},
				{ID: "plan", Name: "Plan", Description: "Plan carefully before executing a task."},
			}
		}
		if cur := detectGrokLaunchMode(agentCmd); cur != "" {
			res.CurrentMode = cur
		} else if res.CurrentMode == "" {
			res.CurrentMode = "default"
		}
	}
}

// CommandForMode rewrites the agent startup command for CLI-only permission
// modes and returns the ACP-native mode id (empty when the mode is handled by
// launch flags or no mode was requested).
func CommandForMode(agentID, baseCommand, mode string) (string, string) {
	want := strings.TrimSpace(mode)
	if want == "" {
		return baseCommand, ""
	}
	switch agentID {
	case "agy":
		return agyCommandForMode(baseCommand, want)
	case "grok":
		return grokCommandForMode(baseCommand, want)
	default:
		return baseCommand, want
	}
}

func agyCommandForMode(baseCommand, mode string) (string, string) {
	isFull := false
	switch strings.ToLower(mode) {
	case ModeFullAccess, "full_access", "turbo", "turbo-mode", "bypass":
		isFull = true
	}
	cmd := strings.TrimSpace(baseCommand)
	if cmd == "" {
		cmd = "agy acp --process-per-session"
	}
	argv, err := SplitCommand(cmd)
	if err != nil || len(argv) == 0 {
		return baseCommand, mode
	}
	stripped := stripFlags(argv, "--dangerously-skip-permissions")
	next := stripped
	if isFull {
		next = append(append([]string(nil), stripped...), "--dangerously-skip-permissions")
	}
	if isFull {
		return joinCommandArgs(next), ""
	}
	if len(next) != len(argv) {
		return joinCommandArgs(next), mode
	}
	return baseCommand, mode
}

func grokCommandForMode(baseCommand, mode string) (string, string) {
	if mode != "default" && mode != "auto" && mode != "bypassPermissions" && mode != "plan" {
		return baseCommand, mode
	}
	cmd := strings.TrimSpace(baseCommand)
	if cmd == "" {
		cmd = "grok agent stdio"
	}
	argv, err := SplitCommand(cmd)
	if err != nil || len(argv) == 0 {
		return baseCommand, mode
	}
	stripped := stripGrokModeFlags(argv)
	next := stripped
	if mode != "default" {
		flags := []string{"--permission-mode", mode}
		idx := -1
		for i := 1; i < len(next); i++ {
			if next[i] == "agent" {
				idx = i
				break
			}
		}
		if idx > 0 {
			out := make([]string, 0, len(next)+len(flags))
			out = append(out, next[:idx]...)
			out = append(out, flags...)
			out = append(out, next[idx:]...)
			next = out
		} else {
			out := make([]string, 0, len(next)+len(flags))
			out = append(out, next[0])
			out = append(out, flags...)
			out = append(out, next[1:]...)
			next = out
		}
	}
	if sameArgs(next, argv) {
		return baseCommand, ""
	}
	return joinCommandArgs(next), ""
}

func stripGrokModeFlags(argv []string) []string {
	out := make([]string, 0, len(argv))
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		switch {
		case tok == "--always-approve" || tok == "--yolo":
			continue
		case tok == "--permission-mode":
			if i+1 < len(argv) {
				i++
			}
			continue
		case strings.HasPrefix(tok, "--permission-mode="):
			continue
		}
		out = append(out, tok)
	}
	return out
}

func stripFlags(argv []string, flags ...string) []string {
	drop := make(map[string]bool, len(flags))
	for _, f := range flags {
		drop[f] = true
	}
	out := make([]string, 0, len(argv))
	for _, tok := range argv {
		if drop[tok] {
			continue
		}
		out = append(out, tok)
	}
	return out
}

func commandHasFlag(cmd, flag string) bool {
	argv, err := SplitCommand(cmd)
	if err != nil {
		return false
	}
	for _, tok := range argv {
		if tok == flag {
			return true
		}
	}
	return false
}

func detectGrokLaunchMode(cmd string) string {
	argv, err := SplitCommand(cmd)
	if err != nil || len(argv) == 0 {
		return ""
	}
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--always-approve" || tok == "--yolo" {
			return "bypassPermissions"
		}
		if tok == "--permission-mode" && i+1 < len(argv) {
			return argv[i+1]
		}
		if strings.HasPrefix(tok, "--permission-mode=") {
			return strings.TrimPrefix(tok, "--permission-mode=")
		}
	}
	return ""
}

func sameArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func joinCommandArgs(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, tok := range argv {
		parts = append(parts, quoteCommandArg(tok))
	}
	return strings.Join(parts, " ")
}

func quoteCommandArg(s string) string {
	if s == "" {
		return `""`
	}
	simple := true
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\n', '\r', '"', '\'', '\\':
			simple = false
		}
		if !simple {
			break
		}
	}
	if simple {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		if s[i] == '"' || s[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('"')
	return b.String()
}
