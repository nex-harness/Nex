package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// DefaultUsageCommand returns the built-in quota/usage query command for an ACP
// agent when the official CLI exposes one.
//
// grok Build 1.x only supports `grok usage` through the TUI or the daemon route;
// on the shell route the command exits with "can't show your plan's usage here
// yet". ProbeUsage falls back to the `_x.ai/billing` ACP extension there.
func DefaultUsageCommand(agentID string) (string, bool) {
	switch agentID {
	case "agy":
		return "agy usage --json", true
	case "grok":
		return "grok usage --json", true
	default:
		return "", false
	}
}

type usageEnvelope struct {
	Response string `json:"response"`
	Command  struct {
		Data struct {
			Description string           `json:"description"`
			Groups      []usageGroupWire `json:"groups"`
		} `json:"data"`
	} `json:"command"`
	Groups []usageGroupWire `json:"groups"`
}

type usageGroupWire struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Buckets     []usageBucketWire `json:"buckets"`
}

type usageBucketWire struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	RemainingPercent  *float64 `json:"remaining_percent"`
	ResetTime         string   `json:"reset_time"`
	ResetAt           string   `json:"reset_at"`
}

// grokBillingConfig mirrors the payload returned by Grok's `_x.ai/billing` ACP
// extension (also accepted from `grok usage --json` on newer builds).
type grokBillingConfig struct {
	CreditUsagePercent *float64 `json:"creditUsagePercent"`
	CurrentPeriod      *struct {
		Type  string `json:"type"`
		Start string `json:"start"`
		End   string `json:"end"`
	} `json:"currentPeriod"`
	OnDemandCap *struct {
		Val float64 `json:"val"`
	} `json:"onDemandCap"`
	OnDemandUsed *struct {
		Val float64 `json:"val"`
	} `json:"onDemandUsed"`
	PrepaidBalance     *struct {
		Val float64 `json:"val"`
	} `json:"prepaidBalance"`
	IsUnifiedBillingUser bool   `json:"isUnifiedBillingUser"`
	BillingPeriodStart   string `json:"billingPeriodStart"`
	BillingPeriodEnd     string `json:"billingPeriodEnd"`
}

type grokBillingPayload struct {
	Config           *grokBillingConfig `json:"config"`
	SubscriptionTier string             `json:"subscription_tier"`
	// Some builds return config fields at the top level.
	CreditUsagePercent *float64 `json:"creditUsagePercent"`
	CurrentPeriod      *struct {
		Type  string `json:"type"`
		Start string `json:"start"`
		End   string `json:"end"`
	} `json:"currentPeriod"`
	OnDemandCap *struct {
		Val float64 `json:"val"`
	} `json:"onDemandCap"`
	OnDemandUsed *struct {
		Val float64 `json:"val"`
	} `json:"onDemandUsed"`
	PrepaidBalance     *struct {
		Val float64 `json:"val"`
	} `json:"prepaidBalance"`
	IsUnifiedBillingUser bool   `json:"isUnifiedBillingUser"`
	BillingPeriodStart   string `json:"billingPeriodStart"`
	BillingPeriodEnd     string `json:"billingPeriodEnd"`
}

// ProbeUsage runs the agent's official usage/quota CLI command on this Runner and
// normalizes the output (JSON quota buckets for agy/generic agents, or raw text).
// agentCmd is the agent startup command used for ACP extension fallbacks.
func ProbeUsage(ctx context.Context, agentID, usageCmd, agentCmd, cwd string) UsageResult {
	res := probeUsageViaCommand(ctx, agentID, usageCmd, cwd)
	if agentID != "grok" {
		return res
	}
	// grok Build 1.x has no shell-route plan usage. Fall back to the
	// `_x.ai/billing` ACP extension, which works on both 1.x and 2.0.
	if res.OK && len(res.Groups) > 0 {
		return res
	}
	billing, billingErr := probeGrokBillingUsage(ctx, agentCmd, cwd)
	if billingErr == nil && billing.OK && len(billing.Groups) > 0 {
		return billing
	}
	return res
}

func probeUsageViaCommand(ctx context.Context, agentID, customCmd, cwd string) UsageResult {
	now := time.Now().UTC()
	res := UsageResult{
		AgentID:   agentID,
		FetchedAt: now.Format(time.RFC3339),
	}
	cmdText := strings.TrimSpace(customCmd)
	if cmdText == "" {
		def, ok := DefaultUsageCommand(agentID)
		if !ok {
			res.Error = fmt.Sprintf("ACP: no usage command is configured for %q", agentID)
			return res
		}
		cmdText = def
	}
	res.Supported = true
	res.Command = cmdText

	argv, err := SplitCommand(cmdText)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if len(argv) == 0 {
		res.Supported = false
		res.Error = "ACP: usage command is empty"
		return res
	}
	bin, err := lookBinary(argv[0])
	if err != nil {
		res.Error = err.Error()
		return res
	}

	timeout := 20 * time.Second
	if agentID == "agy" {
		// agy refreshes Google OAuth/quota caches; a cold network can take far
		// longer than a plain CLI call. Keep enough headroom for its own error.
		timeout = 45 * time.Second
	}
	attempts := 1
	// Retry a fast transient failure once (e.g. a momentary TLS/network error).
	// Slow attempts are not repeated to avoid multi-minute hangs in the UI.
	if agentID == "agy" {
		attempts = 2
	}

	var last UsageResult
	for attempt := 1; attempt <= attempts; attempt++ {
		started := time.Now()
		clean, runErr, timedOut := executeUsageCLI(ctx, bin, argv[1:], cwd, timeout)
		last = parseUsageCLIOutput(res, clean, runErr, timedOut, now, agentID)
		if last.OK {
			return last
		}
		if attempt >= attempts {
			break
		}
		if time.Since(started) > 15*time.Second || !transientUsageError(last.Error) {
			break
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(400 * time.Millisecond):
		}
	}
	return last
}

func executeUsageCLI(ctx context.Context, bin string, args []string, cwd string, timeout time.Duration) (string, error, bool) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Dir = cwd
	for _, k := range []string{
		"HOME", "USER", "PATH", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL",
		"SYSTEMROOT", "USERPROFILE", "LOCALAPPDATA", "APPDATA",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR",
		"SSL_CERT_FILE", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "NPM_CONFIG_REGISTRY",
		"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "CODEX_API_KEY", "GEMINI_API_KEY",
	} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "TERM=dumb")
	rawOut, runErr := cmd.CombinedOutput()
	clean := strings.TrimSpace(ansiRe.ReplaceAllString(string(rawOut), ""))
	timedOut := runCtx.Err() == context.DeadlineExceeded
	return clean, runErr, timedOut
}

func parseUsageCLIOutput(base UsageResult, clean string, runErr error, timedOut bool, now time.Time, agentID string) UsageResult {
	res := base
	res.FetchedAt = now.Format(time.RFC3339)
	if timedOut {
		res.Error = "ACP: usage query timed out"
		if agentID == "agy" {
			res.Error = "agy usage could not reach Google's quota service in time; check the Runner network or proxy and retry"
		}
		return res
	}

	if jsonBytes := extractJSONObject(clean); len(jsonBytes) > 0 {
		res.RawJSON = json.RawMessage(jsonBytes)
		env := usageEnvelope{}
		if json.Unmarshal(jsonBytes, &env) == nil {
			groups := env.Command.Data.Groups
			if len(groups) == 0 {
				groups = env.Groups
			}
			res.Groups = normalizeUsageGroups(groups)
			if env.Response != "" {
				res.RawText = strings.TrimSpace(env.Response)
			}
			if len(res.Groups) == 0 && strings.Contains(clean, "creditUsagePercent") {
				if grokGroups, grokDesc, grokPlan, err := normalizeGrokBilling(jsonBytes); err == nil && len(grokGroups) > 0 {
					res.Groups = grokGroups
					if grokDesc != "" {
						res.RawText = grokDesc
					}
					if grokPlan != "" {
						res.Plan = grokPlan
					}
				}
			}
			if runErr != nil && len(res.Groups) == 0 && res.RawText == "" {
				res.Error = clean
				if res.Error == "" {
					res.Error = runErr.Error()
				}
				return normalizeUsageError(res, agentID)
			}
			res.OK = true
			if res.RawText == "" && len(res.Groups) == 0 {
				res.RawText = truncateUsageText(clean)
			}
			finalizeUsageSummary(&res, now)
			return res
		}
	}

	// Non-JSON output: treat explicit error lines or non-zero exit codes as failures.
	lower := strings.ToLower(clean)
	if runErr != nil || strings.HasPrefix(lower, "error:") || strings.Contains(lower, "can't show") || strings.Contains(lower, "timed out waiting for authentication") {
		msg := strings.TrimSpace(clean)
		msg = strings.TrimPrefix(msg, "Error:")
		msg = strings.TrimSpace(msg)
		if msg == "" && runErr != nil {
			msg = runErr.Error()
		}
		if msg == "" {
			msg = "usage command failed"
		}
		res.Error = msg
		return normalizeUsageError(res, agentID)
	}
	res.OK = true
	res.RawText = truncateUsageText(clean)
	return res
}

func normalizeUsageError(res UsageResult, agentID string) UsageResult {
	lower := strings.ToLower(res.Error)
	if agentID == "agy" && (strings.Contains(lower, "timed out waiting for authentication") || strings.Contains(lower, "tls handshake")) {
		res.Error = "agy usage could not reach Google's authentication service (network/TLS timeout); check the Runner network or proxy and retry"
	}
	return res
}

func normalizeUsageGroups(groups []usageGroupWire) []UsageGroup {
	if len(groups) == 0 {
		return nil
	}
	out := make([]UsageGroup, 0, len(groups))
	for _, g := range groups {
		buckets := make([]UsageBucket, 0, len(g.Buckets))
		for _, b := range g.Buckets {
			fraction := 0.0
			switch {
			case b.RemainingFraction != nil:
				fraction = *b.RemainingFraction
			case b.RemainingPercent != nil:
				fraction = *b.RemainingPercent / 100
			}
			fraction = clampFraction(fraction)
			reset := strings.TrimSpace(b.ResetTime)
			if reset == "" {
				reset = strings.TrimSpace(b.ResetAt)
			}
			name := strings.TrimSpace(b.Name)
			if name == "" {
				name = strings.TrimSpace(b.Window)
			}
			if name == "" {
				name = strings.TrimSpace(b.ID)
			}
			if name == "" {
				name = "Quota"
			}
			buckets = append(buckets, UsageBucket{
				ID:                strings.TrimSpace(b.ID),
				Name:              name,
				Window:            strings.TrimSpace(b.Window),
				RemainingFraction: fraction,
				RemainingPercent:  fraction * 100,
				ResetAt:           reset,
			})
		}
		if len(buckets) == 0 {
			continue
		}
		name := strings.TrimSpace(g.Name)
		if name == "" {
			name = "Usage"
		}
		out = append(out, UsageGroup{
			Name:        name,
			Description: strings.TrimSpace(g.Description),
			Buckets:     buckets,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// normalizeGrokBilling converts Grok's billing payload into usage groups. The
// payload reports the share of plan credits already used (creditUsagePercent),
// so the exposed bucket is the remaining share for UI consistency.
func normalizeGrokBilling(raw []byte) ([]UsageGroup, string, string, error) {
	var payload grokBillingPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, "", "", err
	}
	cfg := payload.Config
	if cfg == nil && payload.CreditUsagePercent != nil {
		cfg = &grokBillingConfig{
			CreditUsagePercent:   payload.CreditUsagePercent,
			CurrentPeriod:        payload.CurrentPeriod,
			OnDemandCap:          payload.OnDemandCap,
			OnDemandUsed:         payload.OnDemandUsed,
			PrepaidBalance:       payload.PrepaidBalance,
			IsUnifiedBillingUser: payload.IsUnifiedBillingUser,
			BillingPeriodStart:   payload.BillingPeriodStart,
			BillingPeriodEnd:     payload.BillingPeriodEnd,
		}
	}
	if cfg == nil || cfg.CreditUsagePercent == nil {
		return nil, "", "", errors.New("grok billing response did not include usage data")
	}
	used := clampPercent(*cfg.CreditUsagePercent)
	remaining := (100 - used) / 100

	window := "weekly"
	label := "Weekly Limit Remaining"
	periodType := ""
	if cfg.CurrentPeriod != nil {
		periodType = strings.ToUpper(cfg.CurrentPeriod.Type)
	}
	switch {
	case strings.Contains(periodType, "MONTH"):
		window, label = "monthly", "Monthly Limit Remaining"
	case strings.Contains(periodType, "DAY"):
		window, label = "daily", "Daily Limit Remaining"
	case strings.Contains(periodType, "WEEK"):
		window, label = "weekly", "Weekly Limit Remaining"
	}
	reset := ""
	if cfg.CurrentPeriod != nil {
		reset = strings.TrimSpace(cfg.CurrentPeriod.End)
	}
	if reset == "" {
		reset = strings.TrimSpace(cfg.BillingPeriodEnd)
	}
	buckets := []UsageBucket{{
		ID:                "grok-" + window,
		Name:              label,
		Window:            window,
		RemainingFraction: remaining,
		RemainingPercent:  remaining * 100,
		ResetAt:           reset,
	}}
	if cfg.OnDemandCap != nil && cfg.OnDemandCap.Val > 0 {
		usedOD := 0.0
		if cfg.OnDemandUsed != nil {
			usedOD = cfg.OnDemandUsed.Val
		}
		frac := clampFraction(1 - usedOD/cfg.OnDemandCap.Val)
		buckets = append(buckets, UsageBucket{
			ID:                "grok-on-demand",
			Name:              "Pay-as-you-go credits left",
			Window:            "on-demand",
			RemainingFraction: frac,
			RemainingPercent:  frac * 100,
		})
	}

	plan := strings.TrimSpace(payload.SubscriptionTier)
	descParts := []string{}
	if plan != "" {
		descParts = append(descParts, plan)
	}
	descParts = append(descParts, fmt.Sprintf("%.0f%% of %s credits used", used, window))
	desc := strings.Join(descParts, " · ")

	groups := []UsageGroup{{
		Name:        "Grok Build",
		Description: desc,
		Buckets:     buckets,
	}}
	return groups, desc, plan, nil
}

// probeGrokBillingUsage queries Grok's `_x.ai/billing` ACP extension. It works
// with grok Build 1.x, where `grok usage` is unavailable on the shell route.
func probeGrokBillingUsage(ctx context.Context, agentCmd, cwd string) (UsageResult, error) {
	now := time.Now().UTC()
	res := UsageResult{
		AgentID:   "grok",
		Supported: true,
		Command:   "acp:_x.ai/billing",
		FetchedAt: now.Format(time.RFC3339),
	}
	c, err := StartWithCommand(ctx, "grok", agentCmd, cwd, nil)
	if err != nil {
		res.Error = err.Error()
		return res, err
	}
	defer c.Close()

	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var rawMsg json.RawMessage
	if err := c.Call(callCtx, "_x.ai/billing", map[string]any{"includeAi": true}, &rawMsg); err != nil {
		res.Error = err.Error()
		return res, err
	}
	res.RawJSON = rawMsg
	groups, desc, plan, err := normalizeGrokBilling(rawMsg)
	if err != nil {
		res.Error = err.Error()
		return res, err
	}
	res.Groups = groups
	res.RawText = desc
	res.Plan = plan
	res.OK = true
	finalizeUsageSummary(&res, now)
	return res, nil
}

func finalizeUsageSummary(res *UsageResult, now time.Time) {
	var minFrac *float64
	var earliestReset time.Time
	for gi := range res.Groups {
		for bi := range res.Groups[gi].Buckets {
			b := &res.Groups[gi].Buckets[bi]
			f := b.RemainingFraction
			if minFrac == nil || f < *minFrac {
				minFrac = &f
			}
			if b.ResetAt == "" {
				continue
			}
			t, err := time.Parse(time.RFC3339, b.ResetAt)
			if err != nil {
				t, err = time.Parse(time.RFC3339Nano, b.ResetAt)
			}
			if err != nil || !t.After(now) {
				continue
			}
			b.ResetAfterSeconds = int64(time.Until(t).Seconds())
			if b.ResetAfterSeconds < 0 {
				b.ResetAfterSeconds = 0
			}
			if earliestReset.IsZero() || t.Before(earliestReset) {
				earliestReset = t
			}
		}
	}
	res.MinRemainingFraction = minFrac
	if !earliestReset.IsZero() {
		res.NextResetAt = earliestReset.UTC().Format(time.RFC3339)
	}
}

func extractJSONObject(raw string) []byte {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
		return []byte(trimmed)
	}
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		cand := trimmed[start : end+1]
		if json.Valid([]byte(cand)) {
			return []byte(cand)
		}
	}
	return nil
}

func truncateUsageText(s string) string {
	if len(s) <= 8192 {
		return s
	}
	return s[:8192] + "\n…"
}

func clampFraction(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func transientUsageError(msg string) bool {
	lower := strings.ToLower(msg)
	for _, needle := range []string{
		"timed out", "timeout", "tls handshake", "connection reset", "connection refused",
		"network is unreachable", "i/o timeout", "deadline exceeded", "temporary failure",
		"no such host",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
