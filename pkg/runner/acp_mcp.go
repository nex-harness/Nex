package runner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/computer"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

// This allowlist is intentionally independent of the native coding tools.
// In particular, a plugin adding a new tool must never opt it into ACP.
var acpToolGroup = map[string]string{
	"list_sessions": "sessions", "search_sessions": "sessions", "read_session_context": "sessions",
	"list_runners": "runners", "subagent": "delegate", "send_message": "delegate",
	"schedule_task": "schedule", "codemode": "codemode", "publish_artifact": "artifact",
	"team_task_board": "team", "team_mailbox": "team", "browser": "browser", "computer": "computer",
	"memory_save": "memory", "memory_delete": "memory", "memory_list": "memory", "memory_read": "memory",
	"generate_image": "image", "todo_write": "todo", "todo_read": "todo", "ask_user_question": "questions",
}

// Do not allow internal SpawnRequest fields such as permission_mode or model
// to pass through the public schema via JSON additional properties.
type acpTool struct{ tools.Tool }

func (t acpTool) Execute(ctx context.Context, dir string, args json.RawMessage, update tools.UpdateFunc) (tools.Result, error) {
	if t.Name() == "subagent" {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(t.Definition().InputSchema, &schema) != nil || json.Unmarshal(args, &fields) != nil {
			return tools.Result{}, errors.New("invalid subagent input")
		}
		for key := range fields {
			if _, ok := schema.Properties[key]; !ok {
				return tools.Result{}, errors.New("unsupported subagent argument: " + key)
			}
		}
	}
	return t.Tool.Execute(ctx, dir, args, update)
}

func (n *Node) startACPMCP(ctx context.Context, sess store.SessionRecord, cfg acp.Config, hasUI bool) ([]map[string]any, func(), error) {
	noop := func() {}
	if len(cfg.Tools) == 0 {
		return nil, noop, nil
	}
	if cfg.RunnerID != n.cfg.RunnerID || !cfg.Enabled || sess.RunnerID != n.cfg.RunnerID || sess.ProviderID != "acp:"+cfg.AgentID {
		return nil, noop, errors.New("invalid ACP tool scope")
	}
	ws := sess.WorkspacePath
	lookup := &runnerSessionLookup{node: n}
	memory := &runnerMemoryStore{node: n}
	todo := tools.NewTodoStore()
	writeTodo := tools.NewTodoWriteTool(todo)
	if slices.Contains(cfg.Tools, "todo") {
		if h, err := n.restorePrompt(ctx, sess.ID); err == nil {
			writeTodo.Restore(h.todos)
		}
	}
	candidates := []tools.Tool{
		tools.NewListSessionsTool(lookup, sess.ID, ws), tools.NewSearchSessionsTool(lookup, ws), tools.NewReadSessionContextTool(lookup, sess.ID),
		tools.NewMemoryListTool(memory, ws), tools.NewMemoryReadTool(memory, ws), tools.NewMemorySaveTool(memory, ws), tools.NewMemoryDeleteToolScoped(memory, ws),
		writeTodo, tools.NewTodoReadTool(todo), tools.NewAskUserQuestionTool(&sessionUIBridge{node: n, sessionID: sess.ID, hasUI: hasUI}),
	}
	if slices.Contains(cfg.Tools, "image") {
		if _, _, err := n.resolveImageProvider(ctx, ""); err == nil {
			candidates = append(candidates, tools.NewGenerateImageToolWithModels(n.resolveImageProvider, n.listAvailableImageModels(ctx)))
		}
	}
	if slices.Contains(cfg.Tools, "browser") && n.cfg.Browser != nil && n.cfg.Browser.Enabled() {
		candidates = append(candidates, n.cfg.Browser.SessionTool(sess.ID, ws))
	}
	if slices.Contains(cfg.Tools, "computer") {
		if n.cfg.DisplayManager != nil && n.cfg.DisplayManager.Enabled() && n.cfg.DisplayManager.Available() {
			candidates = append(candidates, computer.NewDisplayTool(n.cfg.DisplayManager, sess.ID, ws))
		} else if n.cfg.Computer != nil && n.cfg.Computer.Enabled() {
			candidates = append(candidates, n.cfg.Computer.SessionTool(sess.ID, ws))
		}
	}
	var hooks agent.Hooks
	release := noop
	needsExtensions := false
	for _, g := range cfg.Tools {
		switch g {
		case "runners", "delegate", "schedule", "codemode", "artifact", "team":
			needsExtensions = true
		}
	}
	if needsExtensions && n.cfg.Extensions != nil {
		extra, _, h, cleanup, err := n.cfg.Extensions.PrepareSession(ctx, sess, n, hasUI)
		if err != nil {
			return nil, noop, err
		}
		if cleanup != nil {
			release = cleanup
		}
		hooks = h
		candidates = append(candidates, extra...)
	}
	var allowed []tools.Tool
	seen := map[string]bool{}
	for _, t := range candidates {
		group := acpToolGroup[t.Name()]
		if group == "" || !slices.Contains(cfg.Tools, group) || seen[t.Name()] || t.Category() == "plugin" {
			continue
		}
		seen[t.Name()] = true
		if t.Name() == "subagent" {
			bindACPReports(ctx, t)
		}
		allowed = append(allowed, acpTool{t})
	}
	if len(allowed) == 0 {
		release()
		return nil, noop, nil
	}
	// ExecuteTool is the same validator, plugin hook and approval path used by
	// native turns. Agent notifications already carry the tool transcript.
	launchCmd, _ := acp.CommandForMode(cfg.AgentID, cfg.Command, sess.AcpMode)
	permMode := acpToolPermissionMode(launchCmd, sess.AcpMode, "")
	executor := agent.NewLoop(agent.LoopConfig{
		SessionID: sess.ID, RunnerID: n.cfg.RunnerID, WorkDir: ws, Tools: allowed, Hooks: hooks,
		PermissionMode: permMode,
		ApprovalGrants: n.getOrCreateApprovalGrants(sess.ID, ws),
		Approver:       &runnerApprover{node: n, sessionID: sess.ID, hasUI: hasUI},
		OnEvent: func(ev agent.Event) {
			if ev.Type != agent.EventApprovalRequested && ev.Type != agent.EventApprovalResolved && !(ev.Type == agent.EventToolExecutionEnd && ev.ToolName == "todo_write") {
				return
			}
			b, _ := json.Marshal(ev)
			n.recordAndEmitSessionEvent(context.Background(), sess.ID, 0, string(ev.Type), b, nil)
		},
	}, nil)
	if run, _ := ctx.Value(acpRunKey{}).(*acpRun); run != nil {
		run.attachMCPLoop(executor)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "nex", Version: "1"}, nil)
	for _, t := range allowed {
		def := t.Definition()
		srv.AddTool(&mcp.Tool{Name: t.Name(), Description: def.Description, InputSchema: def.InputSchema}, func(callCtx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			call := ai.ToolCallBlock("mcp_"+uuid.NewString(), t.Name(), req.Params.Arguments)
			res, err := executor.ExecuteTool(callCtx, 0, call)
			if err != nil && res.Output == "" {
				res.Output = err.Error()
			}
			out := &mcp.CallToolResult{IsError: res.IsError || err != nil, Content: []mcp.Content{&mcp.TextContent{Text: res.Output}}}
			for _, b := range res.ExtraBlocks {
				if b.Type == ai.BlockImage && b.DataB64 != "" {
					if data, err := base64.StdEncoding.DecodeString(b.DataB64); err == nil {
						out.Content = append(out.Content, &mcp.ImageContent{MIMEType: b.MimeType, Data: data})
					}
				}
			}
			return out, nil
		})
	}
	servers, stop, err := serveACPMCP(ctx, srv)
	if err != nil {
		release()
		return nil, noop, err
	}
	return servers, func() { stop(); release() }, nil
}

// buildACPMCPPromptReminder returns a lightweight system reminder appended to ACP
// prompt blocks when interactive Nex MCP tools (such as `ask_user_question`) are
// enabled for the session. Many ACP CLIs expose their own built-in question tools
// that degrade to plain numbered text over ACP stdio; this nudges them to use the
// connected `nex` MCP server so Nex renders native interactive question cards.
func buildACPMCPPromptReminder(cfg acp.Config, hasUI bool) string {
	if !hasUI || !slices.Contains(cfg.Tools, "questions") {
		return ""
	}
	return "<system-reminder>\n" +
		"You are running inside Nex with an interactive UI connected via the `nex` MCP server.\n" +
		"Whenever you need to ask the user clarifying or multiple-choice questions, ALWAYS call the `nex` MCP tool `ask_user_question` " +
		"(for example via `call_mcp_tool` with `ServerName: \"nex\"`, `ToolName: \"ask_user_question\"`, " +
		"`Arguments: {\"questions\": [{\"header\": \"...\", \"question\": \"...\", \"options\": [{\"label\": \"...\", \"description\": \"...\"}], \"multi_select\": false}]}`).\n" +
		"Do NOT call your built-in `ask_question` / `AskUserQuestion` tool or print plain-text `[1] [2]` option lists, because built-in question tools cannot render interactive UI cards over ACP.\n" +
		"</system-reminder>"
}
