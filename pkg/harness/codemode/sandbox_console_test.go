package codemode

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func runSandboxScript(t *testing.T, script string) (string, bool) {
	t.Helper()
	pool := NewPool(&stubRemoteCaller{})
	defer pool.Close()
	tool := NewTool(pool, NewSessionKV(), func(context.Context, string, bool, json.RawMessage) error { return nil })
	argBytes, _ := json.Marshal(map[string]string{"code": script})
	res, err := tool.Execute(context.Background(), "", argBytes, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	return res.Output, res.IsError
}

// Models habitually write console.log; the sandbox must accept it instead of
// raising ReferenceError (which, inside a catch handler that also logs, used to
// surface as the opaque "codemode error: map[]").
func TestSandboxConsoleShimCollectsOutput(t *testing.T) {
	out, isErr := runSandboxScript(t, `
async function main() { return "ok"; }
try {
  const r = await main();
  console.log("result:", r, {nested: 1});
  console.warn("careful");
  console.error("bad thing");
} catch (e) {
  console.log("ERR: " + e.message);
}`)
	if isErr {
		t.Fatalf("console-using script must succeed, got error: %s", out)
	}
	for _, want := range []string{`result: ok {"nested":1}`, "[console.warn] careful", "[console.error] bad thing"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestSandboxRejectionReportsErrorMessage(t *testing.T) {
	out, isErr := runSandboxScript(t, `throw new TypeError("vision is not a function")`)
	if !isErr {
		t.Fatalf("expected error result, got: %s", out)
	}
	if !strings.Contains(out, "TypeError: vision is not a function") {
		t.Fatalf("rejection must expose the JS error message, got: %s", out)
	}
	if strings.Contains(out, "map[]") {
		t.Fatalf("rejection still rendered as empty map: %s", out)
	}
}

func TestSandboxRejectionReportsNonErrorValue(t *testing.T) {
	out, isErr := runSandboxScript(t, `throw "plain string failure"`)
	if !isErr {
		t.Fatalf("expected error result, got: %s", out)
	}
	if !strings.Contains(out, "plain string failure") {
		t.Fatalf("rejection must expose thrown value, got: %s", out)
	}
}
