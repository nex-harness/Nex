package acp

import (
	"reflect"
	"strings"
	"testing"
)

func TestAugmentProbeModesAgy(t *testing.T) {
	res := ProbeResult{
		CurrentMode: "default",
		Modes: []ModeOption{
			{ID: "default", Name: "Default"},
			{ID: "plan", Name: "Plan"},
		},
	}
	augmentProbeModes("agy", "", &res)
	found := false
	for _, m := range res.Modes {
		if m.ID == ModeFullAccess {
			found = true
			if !strings.Contains(m.Name, "Full access") {
				t.Fatalf("unexpected full-access name: %q", m.Name)
			}
		}
	}
	if !found {
		t.Fatalf("expected synthetic full-access mode, got %+v", res.Modes)
	}
	if res.CurrentMode != "default" {
		t.Fatalf("current mode changed unexpectedly: %q", res.CurrentMode)
	}

	res2 := ProbeResult{CurrentMode: "default", Modes: []ModeOption{{ID: "default"}}}
	augmentProbeModes("agy", "agy acp --process-per-session --dangerously-skip-permissions", &res2)
	if res2.CurrentMode != ModeFullAccess {
		t.Fatalf("expected current mode full-access when launch flag present, got %q", res2.CurrentMode)
	}
}

func TestAugmentProbeModesGrok(t *testing.T) {
	res := ProbeResult{}
	augmentProbeModes("grok", "", &res)
	ids := make([]string, 0, len(res.Modes))
	for _, m := range res.Modes {
		ids = append(ids, m.ID)
	}
	want := []string{"default", "auto", "bypassPermissions", "plan"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("grok modes = %v, want %v", ids, want)
	}
	if res.CurrentMode != "default" {
		t.Fatalf("grok current mode = %q, want default", res.CurrentMode)
	}

	res2 := ProbeResult{}
	augmentProbeModes("grok", "grok --permission-mode bypassPermissions agent stdio", &res2)
	if res2.CurrentMode != "bypassPermissions" {
		t.Fatalf("expected bypassPermissions, got %q", res2.CurrentMode)
	}
	res3 := ProbeResult{}
	augmentProbeModes("grok", "grok --always-approve agent stdio", &res3)
	if res3.CurrentMode != "bypassPermissions" {
		t.Fatalf("expected bypassPermissions from --always-approve, got %q", res3.CurrentMode)
	}
}

func TestCommandForModeAgy(t *testing.T) {
	cmd, acpMode := CommandForMode("agy", "", ModeFullAccess)
	if cmd != "agy acp --process-per-session --dangerously-skip-permissions" || acpMode != "" {
		t.Fatalf("full-access: cmd=%q acpMode=%q", cmd, acpMode)
	}
	cmd, acpMode = CommandForMode("agy", "agy acp --process-per-session", "turbo")
	if !strings.HasSuffix(cmd, "--dangerously-skip-permissions") || acpMode != "" {
		t.Fatalf("turbo alias: cmd=%q acpMode=%q", cmd, acpMode)
	}
	// Selecting an ACP mode must strip a leftover full-access launch flag.
	cmd, acpMode = CommandForMode("agy", "agy acp --process-per-session --dangerously-skip-permissions", "plan")
	if strings.Contains(cmd, "--dangerously-skip-permissions") || acpMode != "plan" {
		t.Fatalf("plan after full-access: cmd=%q acpMode=%q", cmd, acpMode)
	}
	if cmd != "agy acp --process-per-session" {
		t.Fatalf("unexpected stripped command: %q", cmd)
	}
	// ACP modes without an existing flag leave the base command untouched.
	cmd, acpMode = CommandForMode("agy", "", "auto")
	if cmd != "" || acpMode != "auto" {
		t.Fatalf("auto: cmd=%q acpMode=%q", cmd, acpMode)
	}
	// Custom binary paths are preserved and quoted properly.
	cmd, _ = CommandForMode("agy", `"/opt/my agy" acp --process-per-session`, ModeFullAccess)
	if !strings.HasPrefix(cmd, `"/opt/my agy" acp --process-per-session`) || !strings.HasSuffix(cmd, "--dangerously-skip-permissions") {
		t.Fatalf("custom path: cmd=%q", cmd)
	}
}

func TestCommandForModeGrok(t *testing.T) {
	cmd, acpMode := CommandForMode("grok", "", "bypassPermissions")
	if cmd != "grok --permission-mode bypassPermissions agent stdio" || acpMode != "" {
		t.Fatalf("bypass: cmd=%q acpMode=%q", cmd, acpMode)
	}
	cmd, acpMode = CommandForMode("grok", "grok --always-approve agent stdio", "default")
	if cmd != "grok agent stdio" || acpMode != "" {
		t.Fatalf("default after always-approve: cmd=%q acpMode=%q", cmd, acpMode)
	}
	cmd, acpMode = CommandForMode("grok", "/path/grok agent stdio", "plan")
	if cmd != "/path/grok --permission-mode plan agent stdio" || acpMode != "" {
		t.Fatalf("plan: cmd=%q acpMode=%q", cmd, acpMode)
	}
	cmd, acpMode = CommandForMode("grok", "grok agent stdio", "default")
	if cmd != "grok agent stdio" || acpMode != "" {
		t.Fatalf("default unchanged: cmd=%q acpMode=%q", cmd, acpMode)
	}
	cmd, _ = CommandForMode("grok", `"/Applications/Grok Build/grok" agent stdio`, "bypassPermissions")
	if !strings.HasPrefix(cmd, `"/Applications/Grok Build/grok" --permission-mode bypassPermissions agent stdio`) {
		t.Fatalf("quoted path: cmd=%q", cmd)
	}
	// Unknown modes are passed through so ACP configuration can fail closed.
	_, acpMode = CommandForMode("grok", "", "bogus")
	if acpMode != "bogus" {
		t.Fatalf("unknown mode acpMode = %q", acpMode)
	}
}

func TestQuoteCommandArgRoundTrip(t *testing.T) {
	args := []string{"/Applications/Grok Build/grok", "--permission-mode", "bypassPermissions", "agent", "stdio"}
	joined := joinCommandArgs(args)
	parsed, err := SplitCommand(joined)
	if err != nil {
		t.Fatalf("SplitCommand: %v", err)
	}
	if !reflect.DeepEqual(parsed, args) {
		t.Fatalf("round trip = %#v, want %#v (joined=%q)", parsed, args, joined)
	}
}

func TestResolveModePermission(t *testing.T) {
	cases := []struct {
		name      string
		launchCmd string
		requested string
		reported  string
		want      ModePermissionClass
	}{
		{"agy_full_access", "agy acp --process-per-session --dangerously-skip-permissions", ModeFullAccess, "default", ModePermissionFullAccess},
		{"agy_turbo_alias", "agy acp --process-per-session --dangerously-skip-permissions", "turbo", "", ModePermissionFullAccess},
		{"grok_bypass", "grok --permission-mode bypassPermissions agent stdio", "bypassPermissions", "", ModePermissionFullAccess},
		{"claude_dont_ask", "claude-agent-acp", "dontAsk", "", ModePermissionFullAccess},
		{"launch_flag_agy_default_req", "agy acp --process-per-session --dangerously-skip-permissions", "", "default", ModePermissionFullAccess},
		{"launch_flag_grok_always_approve", "grok --always-approve agent stdio", "", "", ModePermissionFullAccess},
		{"launch_flag_codex_bypass", "codex --dangerously-bypass-approvals-and-sandbox", "", "", ModePermissionFullAccess},
		{"launch_flag_permission_mode_eq", "grok --permission-mode=bypassPermissions agent stdio", "", "", ModePermissionFullAccess},
		{"explicit_default_overrides_flag", "agy acp --process-per-session --dangerously-skip-permissions", "default", "full-access", ModePermissionInteractive},
		{"explicit_auto_stays_interactive", "agy acp --process-per-session", "auto", "", ModePermissionInteractive},
		{"explicit_accept_edits_stays_interactive", "agy acp --process-per-session", "accept-edits", "", ModePermissionInteractive},
		{"explicit_plan_stays_interactive", "agy acp --process-per-session", "plan", "", ModePermissionInteractive},
		{"explicit_read_only", "claude-agent-acp", "read-only", "", ModePermissionReadOnly},
		{"reported_full_access_when_req_empty", "claude-agent-acp", "", "bypassPermissions", ModePermissionFullAccess},
		{"reported_read_only_when_req_empty", "claude-agent-acp", "", "read_only", ModePermissionReadOnly},
		{"unknown_fails_closed", "custom-acp", "super-mode", "", ModePermissionInteractive},
		{"empty_fails_closed", "agy acp --process-per-session", "", "", ModePermissionInteractive},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveModePermission(tc.launchCmd, tc.requested, tc.reported); got != tc.want {
				t.Fatalf("ResolveModePermission(%q, %q, %q) = %q, want %q", tc.launchCmd, tc.requested, tc.reported, got, tc.want)
			}
		})
	}
}
