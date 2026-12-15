package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// DefaultUsageCommand returns the built-in quota/usage query command for an ACP
// agent when the official CLI exposes one.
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

// ProbeUsage runs the agent's official usage/quota CLI command on this Runner and
// normalizes the output (JSON quota buckets for agy/generic agents, or raw text).
func ProbeUsage(ctx context.Context, agentID, customCmd, cwd string) UsageResult {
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

	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, argv[1:]...)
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
	if runCtx.Err() == context.DeadlineExceeded {
		res.Error = "ACP: usage query timed out"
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
			if runErr != nil && len(res.Groups) == 0 && res.RawText == "" {
				res.Error = clean
				if res.Error == "" {
					res.Error = runErr.Error()
				}
				return res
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
		return res
	}
	res.OK = true
	res.RawText = truncateUsageText(clean)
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
			if fraction < 0 {
				fraction = 0
			}
			if fraction > 1 {
				fraction = 1
			}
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
			if b.ResetAt != "" {
				if t, err := time.Parse(time.RFC3339, b.ResetAt); err == nil {
					if t.After(now) {
						b.ResetAfterSeconds = int64(time.Until(t).Seconds())
						if b.ResetAfterSeconds < 0 {
							b.ResetAfterSeconds = 0
						}
						if earliestReset.IsZero() || t.Before(earliestReset) {
							earliestReset = t
						}
					}
				}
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
