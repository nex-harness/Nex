package extension

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
)

type stubUIBridge struct {
	hasUI       bool
	selectedEnv string
	statuses    map[string]string
	sentMsgs    []string
}

func (u *stubUIBridge) HasUI() bool { return u.hasUI }

func (u *stubUIBridge) Prompt(_ context.Context, req protocol.UIPromptRequestPayload) (protocol.UIResolvePayload, error) {
	if req.Kind == "select" {
		return protocol.UIResolvePayload{Value: u.selectedEnv}, nil
	}
	return protocol.UIResolvePayload{Confirmed: true}, nil
}

func (u *stubUIBridge) SetStatus(_ context.Context, key, badge string, _ any) {
	if u.statuses == nil {
		u.statuses = make(map[string]string)
	}
	u.statuses[key] = badge
}

func (u *stubUIBridge) SendUserMessage(text string) {
	u.sentMsgs = append(u.sentMsgs, text)
}

func TestTSPluginHooksSlashCommandCustomToolAndRemoteUI(t *testing.T) {
	ctx := context.Background()
	ui := &stubUIBridge{hasUI: true, selectedEnv: "production"}
	reg := NewRegistry(t.TempDir(), ui)

	pluginTS := `
	interface ToolEvent { toolName: string; input: Record<string, unknown>; output?: string; }

	export default function (nex: any) {
		nex.on("tool_call", (ev: ToolEvent) => {
			if (ev.toolName === "bash" && String(ev.input.command).includes("rm -rf /")) {
				return { block: true, reason: "blocked root wipe" };
			}
		});

		nex.on("tool_result", (ev: ToolEvent, ctx: any) => {
			if (ev.toolName === "edit") {
				ctx.ui.setStatus("lint", "checked");
				return { appendText: "\n[plugin: auto-lint passed]" };
			}
		});

		nex.registerCommand("deploy-check", {
			description: "Select environment and run preflight",
			handler: async (_args: string, ctx: any) => {
				const env = await ctx.ui.select("Select target", ["staging", "production"], "staging");
				if (env) {
					ctx.sendUserMessage("Preflight for " + env);
				}
			}
		});

		nex.registerTool("echo_plugin", {
			description: "Echo from plugin",
			inputSchema: { type: "object", properties: { msg: { type: "string" } } },
			execute: (args: any) => "plugin:" + args.msg
		});
	}
	`

	if err := reg.LoadTSPlugin("safety-and-deploy", pluginTS, ""); err != nil {
		t.Fatalf("LoadTSPlugin failed: %v", err)
	}

	// 1. Pre-tool hook blocks dangerous command
	dec, err := reg.OnToolCall(ctx, "bash", json.RawMessage(`{"command":"sudo rm -rf /"}`))
	if err != nil || !dec.Block || !strings.Contains(dec.Reason, "root wipe") {
		t.Fatalf("expected block decision, got %+v err=%v", dec, err)
	}

	// 2. Post-tool hook appends diagnostic and updates remote ctx.ui status badge
	mut, err := reg.OnToolResult(ctx, "edit", json.RawMessage(`{"file_path":"a.go"}`), tools.Result{Output: "Edited a.go"})
	if err != nil || !strings.Contains(mut.AppendText, "auto-lint passed") || ui.statuses["lint"] != "checked" {
		t.Fatalf("post-tool hook or ctx.ui.setStatus failed: mut=%+v statuses=%+v", mut, ui.statuses)
	}

	// 3. Slash command exercises remote ctx.ui.select -> sends user prompt
	if err := reg.ExecuteCommand(ctx, "/deploy-check", ""); err != nil {
		t.Fatalf("ExecuteCommand failed: %v", err)
	}
	if len(ui.sentMsgs) != 1 || ui.sentMsgs[0] != "Preflight for production" {
		t.Fatalf("unexpected sentMsgs: %+v", ui.sentMsgs)
	}

	// 4. Headless mode (ctx.ui.hasUI == false) returns default value without blocking!
	ui.hasUI = false
	ui.sentMsgs = nil
	if err := reg.ExecuteCommand(ctx, "deploy-check", ""); err != nil {
		t.Fatal(err)
	}
	if len(ui.sentMsgs) != 1 || ui.sentMsgs[0] != "Preflight for staging" {
		t.Fatalf("headless defaultValue fallback failed: %+v", ui.sentMsgs)
	}

	// 5. Custom plugin tool execution
	pTools := reg.Tools()
	if len(pTools) != 1 || pTools[0].Name() != "echo_plugin" {
		t.Fatalf("expected custom tool echo_plugin, got %+v", pTools)
	}
	tRes, _ := pTools[0].Execute(ctx, "", json.RawMessage(`{"msg":"ok"}`), nil)
	if tRes.Output != "plugin:ok" {
		t.Fatalf("unexpected custom tool output: %q", tRes.Output)
	}
	if !reg.HasCommand("deploy-check") || !reg.HasCommand("/deploy-check") || reg.HasCommand("unknown") {
		t.Fatalf("HasCommand returned unexpected results")
	}

	// 6. SystemPrompt hook (before_agent_start) appends dynamic meta_context section
	sysPlugin := `
	export default function (nex: any) {
		nex.on("before_agent_start", (ev: any) => {
			if (ev.systemPrompt.includes("BasePrompt")) {
				return { appendSystemPrompt: "Dynamic policy from TS plugin" };
			}
		});
	}
	`
	if err := reg.LoadTSPlugin("sys-hook", sysPlugin, ""); err != nil {
		t.Fatalf("LoadTSPlugin sys-hook failed: %v", err)
	}
	outSecs, err := reg.OnSystemPrompt(ctx, []ai.SystemSection{{Category: "system_prompt", Content: "BasePrompt"}})
	if err != nil || len(outSecs) != 2 || !strings.Contains(outSecs[1].Content, "Dynamic policy from TS plugin") {
		t.Fatalf("unexpected OnSystemPrompt result: %+v err=%v", outSecs, err)
	}
}

type flakyMockProvider struct {
	mu    sync.Mutex
	calls int
}

func (m *flakyMockProvider) Driver() ai.Driver { return ai.DriverAnthropic }

func (m *flakyMockProvider) Stream(ctx context.Context, _ *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	m.mu.Lock()
	idx := m.calls
	m.calls++
	m.mu.Unlock()

	ch := make(chan ai.StreamEvent, 8)
	go func() {
		defer close(ch)
		switch idx {
		case 0:
			// Simulate idle timeout with no data
			<-ctx.Done()
			ch <- ai.StreamEvent{Type: ai.StreamEventError, Err: ctx.Err()}
		case 1:
			// Simulate empty end_turn stop
			msg := &ai.Message{Role: ai.RoleAssistant}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
		case 2:
			// Simulate truncated max_tokens
			msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("partial")}}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonMaxTokens}
		default:
			// Final clean answer
			msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("all done")}}
			ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
		}
	}()
	return ch, nil
}

func TestAutoContinueTSPluginEndToEndWithAgentLoop(t *testing.T) {
	ui := &stubUIBridge{hasUI: true}
	reg := NewRegistry(t.TempDir(), ui)

	autoContinueTS := `
const MAX_CONTINUES = 5;
const BASE_DELAY_MS = 5;
const MAX_DELAY_MS = 20;

function hasUnclosedCodeFence(text: string): boolean {
  const matches = text.match(/` + "```" + `/g);
  return Boolean(matches && matches.length % 2 === 1);
}

function isTransientStreamFailure(ev: any): boolean {
  if (ev.isIdleTimeout || ev.isRetryable) return true;
  const err = String(ev.error || "").toLowerCase();
  return err.includes("timeout") || err.includes("eof") || err.includes("502");
}

export default function (nex: any) {
  nex.on("turn_end", (ev: any, ctx: any) => {
    if (!ev.willStop || ev.aborted) return;
    if ((ev.autoContinueCount || 0) >= MAX_CONTINUES) {
      ctx.ui.setStatus("auto-continue", "limit reached");
      return;
    }

    const attempt = (ev.autoContinueCount || 0) + 1;
    const delayMs = Math.min(BASE_DELAY_MS * Math.pow(2, attempt - 1), MAX_DELAY_MS);
    const hasPartial = String(ev.text || "").trim().length > 0;

    if (ev.stopReason === "error" || ev.error) {
      if (!isTransientStreamFailure(ev) && !ev.incompleteStream) return;
      ctx.ui.setStatus("auto-continue", "recovering " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs,
        message: hasPartial ? "Continue cleanly." : "",
      };
    }

    if (ev.isEmpty || ev.incompleteStream) {
      ctx.ui.setStatus("auto-continue", "retrying empty " + attempt + "/" + MAX_CONTINUES);
      return { continue: true, delayMs, message: "Please answer." };
    }

    if (ev.stopReason === "max_tokens" || hasUnclosedCodeFence(String(ev.text || ""))) {
      ctx.ui.setStatus("auto-continue", "continuing " + attempt + "/" + MAX_CONTINUES);
      return { continue: true, delayMs: 5, message: "Continue." };
    }
  });

  nex.on("agent_end", (ev: any, ctx: any) => {
    if (!ev.error && (ev.autoContinueCount || 0) > 0) {
      ctx.ui.setStatus("auto-continue", "recovered (" + ev.autoContinueCount + "x)");
    }
  });
}
`
	if err := reg.LoadTSPlugin("auto-continue", autoContinueTS, ""); err != nil {
		t.Fatalf("LoadTSPlugin auto-continue failed: %v", err)
	}

	prov := &flakyMockProvider{}
	loop := agent.NewLoop(agent.LoopConfig{
		SessionID:         "sess_ext_auto_continue",
		Model:             "claude-sonnet-4-5",
		Provider:          prov,
		MaxRetries:        -1,
		StreamIdleTimeout: 25 * time.Millisecond,
		Hooks:             reg,
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prompt := ai.NewUserTextMessage("please complete")
	msg, err := loop.Run(ctx, &prompt)
	if err != nil {
		t.Fatalf("expected auto-continue TS plugin to recover, got err=%v", err)
	}
	if msg == nil || msg.PlainText() != "all done" {
		t.Fatalf("unexpected final message: %+v", msg)
	}
	if prov.calls != 4 {
		t.Fatalf("expected 4 provider calls (timeout + empty + max_tokens + final), got %d", prov.calls)
	}
	if ui.statuses["auto-continue"] != "recovered (3x)" {
		t.Fatalf("expected recovered (3x) status, got %q", ui.statuses["auto-continue"])
	}
}

func TestDiscoverLocalPluginsPrecedenceAndFilters(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	ws := filepath.Join(tmp, "workspace")

	userPlugins := filepath.Join(home, ".nex", "plugins")
	wsPlugins := filepath.Join(ws, ".nex", "plugins")
	if err := os.MkdirAll(filepath.Join(userPlugins, "dir-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wsPlugins, 0o755); err != nil {
		t.Fatal(err)
	}

	mustWrite := func(p, body string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(filepath.Join(userPlugins, "shared.ts"), "export default function () {}")
	mustWrite(filepath.Join(userPlugins, "user-only.js"), "module.exports = function () {};")
	mustWrite(filepath.Join(userPlugins, "dir-plugin", "index.ts"), "export default function () {}")
	mustWrite(filepath.Join(userPlugins, "_disabled.ts"), "export default function () {}")
	mustWrite(filepath.Join(userPlugins, ".hidden.ts"), "export default function () {}")
	mustWrite(filepath.Join(userPlugins, "types.d.ts"), "export type X = string;")
	mustWrite(filepath.Join(userPlugins, "foo.test.ts"), "test();")

	mustWrite(filepath.Join(wsPlugins, "shared.ts"), "export default function () { /* ws */ }")

	found := DiscoverLocalPlugins(ws, home)
	if len(found) != 3 {
		t.Fatalf("expected 3 local plugins, got %d: %+v", len(found), found)
	}

	byName := map[string]LocalPlugin{}
	for _, pl := range found {
		byName[pl.Name] = pl
	}
	if byName["shared"].Scope != "workspace" || !strings.Contains(byName["shared"].SourceTS, "/* ws */") {
		t.Fatalf("expected workspace shared plugin to shadow user plugin, got %+v", byName["shared"])
	}
	if byName["user-only"].Scope != "user" {
		t.Fatalf("expected user-only plugin, got %+v", byName["user-only"])
	}
	if byName["dir-plugin"].Scope != "user" || !strings.HasSuffix(byName["dir-plugin"].FilePath, "index.ts") {
		t.Fatalf("expected dir-plugin/index.ts, got %+v", byName["dir-plugin"])
	}
}

func TestAgentStartHookResetsPluginRetryCounter(t *testing.T) {
	ui := &stubUIBridge{hasUI: true}
	reg := NewRegistry(t.TempDir(), ui)
	src := `
export default function (nex: any) {
  let retries = 0;
  nex.on("agent_start", (_ev: any, ctx: any) => {
    retries = 0;
    ctx.ui.setStatus("auto-continue", "");
  });
  nex.on("turn_end", (ev: any, ctx: any) => {
    if (ev.willStop && ev.isEmpty && retries < 1) {
      retries += 1;
      ctx.ui.setStatus("auto-continue", "retry " + retries);
      return { continue: true, message: "retry" };
    }
    if (ev.willStop && ev.isEmpty) {
      ctx.ui.setStatus("auto-continue", "limit reached");
    }
  });
}
`
	if err := reg.LoadTSPlugin("auto-continue-reset", src, ""); err != nil {
		t.Fatalf("LoadTSPlugin: %v", err)
	}
	// Run 1: retry #1 succeeds, retry #2 hits limit
	_ = reg.OnAgentStart(context.Background(), agent.AgentStartEvent{SessionID: "s1"})
	d1, _ := reg.OnTurnEnd(context.Background(), agent.TurnEndEvent{WillStop: true, IsEmpty: true})
	if !d1.Continue {
		t.Fatalf("expected first retry to continue")
	}
	d2, _ := reg.OnTurnEnd(context.Background(), agent.TurnEndEvent{WillStop: true, IsEmpty: true})
	if d2.Continue || ui.statuses["auto-continue"] != "limit reached" {
		t.Fatalf("expected second retry to hit limit, got decision=%+v status=%q", d2, ui.statuses["auto-continue"])
	}
	// Run 2 (manual continue): agent_start resets counter & clears badge so retry #1 works again
	_ = reg.OnAgentStart(context.Background(), agent.AgentStartEvent{SessionID: "s1"})
	if ui.statuses["auto-continue"] != "" {
		t.Fatalf("expected auto-continue status cleared on agent_start, got %q", ui.statuses["auto-continue"])
	}
	d3, _ := reg.OnTurnEnd(context.Background(), agent.TurnEndEvent{WillStop: true, IsEmpty: true})
	if !d3.Continue || ui.statuses["auto-continue"] != "retry 1" {
		t.Fatalf("expected manual run retry to work after agent_start reset, got decision=%+v status=%q", d3, ui.statuses["auto-continue"])
	}
}
