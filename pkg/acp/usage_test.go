package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleAgyUsageJSON = `{"conversation_id":"","status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t75%\t2026-12-22T03:04:12Z\nGemini Models\tFive Hour Limit Remaining\t40%\t2026-12-15T16:14:13Z\n","duration_seconds":0,"num_turns":0,"command":{"name":"usage","data":{"description":"quota","groups":[{"name":"Gemini Models","description":"Models within this group","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.75,"reset_time":"2026-12-22T03:04:12Z"},{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.4,"reset_time":"2099-12-15T16:14:13Z"}]},{"name":"Claude and GPT models","description":"Other models","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1}]}]}}}`

func writeFakeUsageScript(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-usage")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestDefaultUsageCommand(t *testing.T) {
	if cmd, ok := DefaultUsageCommand("agy"); !ok || cmd != "agy usage --json" {
		t.Fatalf("unexpected agy usage command: %q %v", cmd, ok)
	}
	if cmd, ok := DefaultUsageCommand("grok"); !ok || cmd != "grok usage --json" {
		t.Fatalf("unexpected grok usage command: %q %v", cmd, ok)
	}
	if cmd, ok := DefaultUsageCommand("claude"); ok || cmd != "" {
		t.Fatalf("claude should not have default usage command, got %q %v", cmd, ok)
	}
	if cmd, ok := DefaultUsageCommand("custom-x"); ok || cmd != "" {
		t.Fatalf("custom agent should not have default usage command, got %q %v", cmd, ok)
	}
}

func TestProbeUsageParsesAgyEnvelope(t *testing.T) {
	script := writeFakeUsageScript(t, `cat <<'EOF'
`+sampleAgyUsageJSON+`
EOF`)
	res := ProbeUsage(context.Background(), "agy", script, "", t.TempDir())
	if !res.Supported || !res.OK || res.Error != "" {
		t.Fatalf("expected successful usage probe, got %+v", res)
	}
	if len(res.Groups) != 2 {
		t.Fatalf("expected 2 usage groups, got %+v", res.Groups)
	}
	if res.Groups[0].Name != "Gemini Models" || len(res.Groups[0].Buckets) != 2 {
		t.Fatalf("unexpected first group: %+v", res.Groups[0])
	}
	b := res.Groups[0].Buckets[0]
	if b.ID != "gemini-weekly" || b.RemainingFraction != 0.75 || b.RemainingPercent != 75 {
		t.Fatalf("unexpected bucket: %+v", b)
	}
	if b.ResetAt != "2026-12-22T03:04:12Z" {
		t.Fatalf("unexpected reset_at: %q", b.ResetAt)
	}
	if res.MinRemainingFraction == nil || *res.MinRemainingFraction != 0.4 {
		t.Fatalf("expected min remaining fraction 0.4, got %v", res.MinRemainingFraction)
	}
	if res.NextResetAt == "" {
		t.Fatalf("expected next_reset_at to be computed")
	}
	if !strings.Contains(res.RawText, "Weekly Limit Remaining") {
		t.Fatalf("expected raw_text from response, got %q", res.RawText)
	}
	if len(res.RawJSON) == 0 {
		t.Fatalf("expected raw_json to be preserved")
	}
	if res.FetchedAt == "" {
		t.Fatalf("expected fetched_at timestamp")
	}
}

func TestProbeUsageHandlesErrorOutputAndUnsupported(t *testing.T) {
	errScript := writeFakeUsageScript(t, `echo "Error: grok usage can't show your plan's usage here yet. Run /usage inside grok instead."`)
	res := ProbeUsage(context.Background(), "grok", errScript, filepath.Join(t.TempDir(), "missing-grok"), t.TempDir())
	if res.OK || res.Error == "" {
		t.Fatalf("expected non-ok usage result with error, got %+v", res)
	}
	if strings.HasPrefix(res.Error, "Error:") {
		t.Fatalf("expected Error prefix to be stripped, got %q", res.Error)
	}
	if !strings.Contains(res.Error, "can't show your plan's usage") {
		t.Fatalf("unexpected error text: %q", res.Error)
	}

	unsupported := ProbeUsage(context.Background(), "claude", "", "", t.TempDir())
	if unsupported.Supported || unsupported.OK || unsupported.Error == "" {
		t.Fatalf("expected unsupported result for claude without command, got %+v", unsupported)
	}
}

func TestProbeUsageTextOutput(t *testing.T) {
	script := writeFakeUsageScript(t, `echo "Remaining: 80% (resets tomorrow)"`)
	res := ProbeUsage(context.Background(), "custom", script, "", t.TempDir())
	if !res.Supported || !res.OK || res.Error != "" {
		t.Fatalf("expected text usage success, got %+v", res)
	}
	if !strings.Contains(res.RawText, "Remaining: 80%") || len(res.Groups) != 0 {
		t.Fatalf("unexpected text usage result: %+v", res)
	}
}

func TestNormalizeGrokBilling(t *testing.T) {
	reset := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	raw := json.RawMessage(fmt.Sprintf(`{"config":{"creditUsagePercent":3.0,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","start":"2026-12-11T14:19:07Z","end":%q},"onDemandCap":{"val":0},"onDemandUsed":{"val":0},"prepaidBalance":{"val":0},"isUnifiedBillingUser":true},"subscription_tier":"SuperGrok"}`, reset.Format(time.RFC3339)))
	groups, desc, plan, err := normalizeGrokBilling(raw)
	if err != nil {
		t.Fatalf("normalizeGrokBilling: %v", err)
	}
	if plan != "SuperGrok" {
		t.Fatalf("plan = %q, want SuperGrok", plan)
	}
	if len(groups) != 1 || groups[0].Name != "Grok Build" || len(groups[0].Buckets) != 1 {
		t.Fatalf("unexpected groups: %+v", groups)
	}
	if !strings.Contains(desc, "SuperGrok") || !strings.Contains(desc, "3% of weekly credits used") {
		t.Fatalf("unexpected description: %q", desc)
	}
	b := groups[0].Buckets[0]
	if b.Name != "Weekly Limit Remaining" || b.Window != "weekly" || b.RemainingFraction != 0.97 || b.RemainingPercent != 97 {
		t.Fatalf("unexpected bucket: %+v", b)
	}
	if b.ResetAt != reset.Format(time.RFC3339) {
		t.Fatalf("reset_at = %q, want %q", b.ResetAt, reset.Format(time.RFC3339))
	}
	summary := UsageResult{Groups: groups}
	finalizeUsageSummary(&summary, time.Now().UTC())
	if summary.MinRemainingFraction == nil || *summary.MinRemainingFraction != 0.97 {
		t.Fatalf("unexpected min remaining: %v", summary.MinRemainingFraction)
	}
	if summary.NextResetAt == "" {
		t.Fatalf("expected next_reset_at to be computed")
	}

	// Top-level config shape (no "config" wrapper) is also accepted.
	raw2 := json.RawMessage(fmt.Sprintf(`{"creditUsagePercent":100,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","end":%q},"subscription_tier":"SuperGrok"}`, reset.Format(time.RFC3339)))
	groups2, _, plan2, err := normalizeGrokBilling(raw2)
	if err != nil || len(groups2) != 1 || groups2[0].Buckets[0].RemainingFraction != 0 || plan2 != "SuperGrok" {
		t.Fatalf("expected top-level shape parsed with 0 remaining and SuperGrok plan, got %+v plan=%q err=%v", groups2, plan2, err)
	}
}

func TestProbeUsageGrokFallsBackToBillingExtension(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agentScript := filepath.Join(t.TempDir(), "fake-grok-agent")
	body := fmt.Sprintf("#!/bin/sh\nexport ACP_HELPER_MODE=billing\nexec %q -test.run=^TestHelperProcess$ -test.paniconexit0=false\n", exe)
	if err := os.WriteFile(agentScript, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	usageScript := writeFakeUsageScript(t, `echo "Error: grok usage can't show your plan's usage here yet. Run /usage inside grok instead."; exit 1`)

	res := ProbeUsage(context.Background(), "grok", usageScript, agentScript, t.TempDir())
	if !res.Supported || !res.OK || res.Error != "" {
		t.Fatalf("expected billing fallback success, got %+v", res)
	}
	if res.Command != "acp:_x.ai/billing" {
		t.Fatalf("command = %q, want acp:_x.ai/billing", res.Command)
	}
	if res.Plan != "SuperGrok" {
		t.Fatalf("plan = %q, want SuperGrok", res.Plan)
	}
	if len(res.Groups) != 1 || len(res.Groups[0].Buckets) != 1 {
		t.Fatalf("unexpected fallback groups: %+v", res.Groups)
	}
	b := res.Groups[0].Buckets[0]
	if b.RemainingFraction != 0.97 || b.Name != "Weekly Limit Remaining" {
		t.Fatalf("unexpected fallback bucket: %+v", b)
	}
	if res.NextResetAt == "" {
		t.Fatalf("expected next_reset_at from billing fallback")
	}
}
