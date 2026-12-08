package skills

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// Property (5d1610f): splitFrontmatter parses arbitrary YAML multiline block scalars (| and >)
// without leaking frontmatter lines into body or dropping non-empty description lines.
func TestProperty_YAMLMultilineBlockScalars(t *testing.T) {
	rng := rand.New(rand.NewSource(88))
	styles := []string{"|", "|-", "|+", ">", ">-", ">+"}
	for trial := 0; trial < 100; trial++ {
		style := styles[trial%len(styles)]
		numLines := 1 + rng.Intn(5)
		var rawLines []string
		var fmBlock strings.Builder
		for l := 0; l < numLines; l++ {
			txt := fmt.Sprintf("line_%d_val_%d", trial, l)
			rawLines = append(rawLines, txt)
			fmBlock.WriteString("  " + txt + "\n")
			if l < numLines-1 && rng.Intn(3) == 0 {
				rawLines = append(rawLines, "")
				fmBlock.WriteString("\n")
			}
		}
		name := fmt.Sprintf("skill-%d", trial)
		bodyText := fmt.Sprintf("# Heading %d\n\nBody paragraph %d.", trial, trial)
		md := fmt.Sprintf("---\nname: %s\ndescription: %s\n%slicense: MIT\n---\n%s",
			name, style, fmBlock.String(), bodyText)

		meta, body := splitFrontmatter(md)
		if meta["name"] != name {
			t.Fatalf("trial %d: name=%q want %q", trial, meta["name"], name)
		}
		if meta["license"] != "MIT" {
			t.Fatalf("trial %d: license=%q want MIT", trial, meta["license"])
		}
		if strings.TrimSpace(body) != bodyText {
			t.Fatalf("trial %d: body mismatch: %q", trial, body)
		}
		for _, rl := range rawLines {
			if rl != "" && !strings.Contains(meta["description"], rl) {
				t.Fatalf("trial %d (%s): description %q missing line %q", trial, style, meta["description"], rl)
			}
		}
	}
}
