package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/harness/browser"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

// TestCodemodeBrowserEnforcesPermissionMode ensures that `codemode` scripts
// invoking `browser.*` / `page.*` write actions cannot bypass the session's
// PermissionMode or interactive approval gate.
func TestCodemodeBrowserEnforcesPermissionMode(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	bMgr := browser.NewManager(t.TempDir(), "run_cm_browser", nil, nil, nil, nil)
	t.Cleanup(bMgr.Close)

	node, err := NewNode(Config{
		RunnerID: "run_cm_browser",
		DataDir:  t.TempDir(),
		Browser:  bMgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Close() })

	w := AttachDefaultSubsystems(node)
	t.Cleanup(w.Close)

	findCodemode := func(extra []tools.Tool) tools.Tool {
		for _, tool := range extra {
			if tool.Name() == "codemode" {
				return tool
			}
		}
		t.Fatal("codemode tool not mounted")
		return nil
	}

	t.Run("read_only_blocks_browser_click", func(t *testing.T) {
		sess, err := node.Store().CreateOrUpdateSession(ctx, store.SessionRecord{
			ID: "sess_cm_ro", RunnerID: "run_cm_browser", WorkspacePath: ws,
			PermissionMode: string(agent.PermissionReadOnly), Title: "ro",
		})
		if err != nil {
			t.Fatal(err)
		}
		extra, _, _, cleanup, err := w.PrepareSession(ctx, sess, node, false)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()

		cm := findCodemode(extra)
		args, _ := json.Marshal(map[string]any{"code": `await browser.click("e1");`})
		res, err := cm.Execute(ctx, ws, args, nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Output, "read-only mode") {
			t.Fatalf("expected read-only denial for codemode browser.click, got %+v", res)
		}
	})

	t.Run("plan_blocks_browser_click", func(t *testing.T) {
		sess, err := node.Store().CreateOrUpdateSession(ctx, store.SessionRecord{
			ID: "sess_cm_plan", RunnerID: "run_cm_browser", WorkspacePath: ws,
			PermissionMode: string(agent.PermissionPlan), Title: "plan",
		})
		if err != nil {
			t.Fatal(err)
		}
		extra, _, _, cleanup, err := w.PrepareSession(ctx, sess, node, false)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()

		cm := findCodemode(extra)
		args, _ := json.Marshal(map[string]any{"code": `await browser.click("e1");`})
		res, err := cm.Execute(ctx, ws, args, nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Output, "plan mode") {
			t.Fatalf("expected plan-mode denial for codemode browser.click, got %+v", res)
		}
	})

	t.Run("interactive_headless_requires_approval", func(t *testing.T) {
		sess, err := node.Store().CreateOrUpdateSession(ctx, store.SessionRecord{
			ID: "sess_cm_int", RunnerID: "run_cm_browser", WorkspacePath: ws,
			PermissionMode: string(agent.PermissionInteractive), Title: "int",
		})
		if err != nil {
			t.Fatal(err)
		}
		extra, _, _, cleanup, err := w.PrepareSession(ctx, sess, node, false)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()

		cm := findCodemode(extra)
		args, _ := json.Marshal(map[string]any{"code": `await browser.click("e1");`})
		res, err := cm.Execute(ctx, ws, args, nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Output, "permission denied") {
			t.Fatalf("expected interactive approval denial in headless mode, got %+v", res)
		}
	})
}
