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
