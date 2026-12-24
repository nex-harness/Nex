package sessionimport

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	_ "modernc.org/sqlite"
)

func TestDetectSource(t *testing.T) {
	nexBundle := `{"format":"nex.session.v1","session":{"id":"sess_1","title":"Demo"},"events":[]}`
	if got := DetectSource([]byte(nexBundle)); got != SourceNex {
		t.Fatalf("expected nex, got %q", got)
	}

	claudeLine := `{"type":"user","sessionId":"abc","parentUuid":null,"message":{"role":"user","content":"hello"}}`
	if got := DetectSource([]byte(claudeLine)); got != SourceClaude {
		t.Fatalf("expected claude, got %q", got)
	}

	codexLine := `{"timestamp":"2026-09-22T16:46:01.188Z","type":"session_meta","payload":{"id":"t1","cwd":"/tmp"}}`
	if got := DetectSource([]byte(codexLine)); got != SourceCodex {
		t.Fatalf("expected codex, got %q", got)
	}

	piLine := `{"type":"session","version":3,"id":"p1","timestamp":"2026-09-23T02:24:10.176Z","cwd":"/tmp"}`
	if got := DetectSource([]byte(piLine)); got != SourcePi {
		t.Fatalf("expected pi, got %q", got)
	}

	zcodeJSON := `{"info":{"id":"sess_z1","title":"ZCode Export"},"messages":[{"info":{"role":"user"},"parts":[{"type":"text","text":"hi"}]}]}`
	if got := DetectSource([]byte(zcodeJSON)); got != SourceZCode {
		t.Fatalf("expected zcode, got %q", got)
	}

	if got := DetectSource([]byte("not json at all")); got != "" {
		t.Fatalf("expected empty source, got %q", got)
	}
}

func TestParseClaude(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"type":"user","isSidechain":true,"sessionId":"s1","cwd":"/repo/app","timestamp":"2026-01-12T10:00:00Z","message":{"role":"user","content":"Warmup"}}`,
		`{"type":"user","isSidechain":false,"sessionId":"s1","cwd":"/repo/app","timestamp":"2026-01-12T10:01:00Z","message":{"role":"user","content":"Fix the login bug"}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"s1","timestamp":"2026-01-12T10:01:02Z","message":{"id":"msg_1","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"thinking","thinking":"Inspecting auth.go"}]}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"s1","timestamp":"2026-01-12T10:01:03Z","message":{"id":"msg_1","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Let me check auth.go"},{"type":"tool_use","id":"tu_1","name":"Read","input":{"file_path":"auth.go"}}]}}`,
		`{"type":"user","isSidechain":false,"sessionId":"s1","timestamp":"2026-01-12T10:01:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":"package auth","is_error":false}]}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"s1","timestamp":"2026-01-12T10:01:06Z","message":{"id":"msg_2","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Fixed!"}]}}`,
		`{"type":"custom-title","customTitle":"Auth Login Bugfix"}`,
	}, "\n")

	conv, err := Parse(SourceAuto, []byte(jsonl), "fallback")
	if err != nil {
		t.Fatalf("Parse Claude failed: %v", err)
	}
	if conv.Source != SourceClaude {
		t.Fatalf("expected claude source, got %q", conv.Source)
	}
	if conv.Session.Title != "Auth Login Bugfix" {
		t.Fatalf("expected custom title, got %q", conv.Session.Title)
	}
	if conv.Session.WorkspacePath != "/repo/app" {
		t.Fatalf("expected workspace /repo/app, got %q", conv.Session.WorkspacePath)
	}
	if conv.Model != "claude-sonnet-4-6" {
		t.Fatalf("expected model claude-sonnet-4-6, got %q", conv.Model)
	}

	// Verify merged assistant msg_1 contains thinking + text + tool_call, and tool_execution_end has output.
	var userMsgs, asstMsgs, toolEnds int
	var foundMergedThinkingAndTool bool
	for _, ev := range conv.Events {
		switch agent.EventType(ev.EventType) {
		case agent.EventMessageEnd:
			var p struct {
				Message ai.Message `json:"message"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				t.Fatalf("unmarshal message_end: %v", err)
			}
			if p.Message.Role == ai.RoleUser {
				userMsgs++
				if p.Message.PlainText() == "Warmup" {
					t.Fatalf("sidechain warmup message should have been skipped")
				}
			} else if p.Message.Role == ai.RoleAssistant {
				asstMsgs++
				var hasThink, hasText, hasTool bool
				for _, blk := range p.Message.Content {
					if blk.Type == ai.BlockThinking {
						hasThink = true
					}
					if blk.Type == ai.BlockText {
						hasText = true
					}
					if blk.Type == ai.BlockToolCall && blk.ToolCallID == "tu_1" {
						hasTool = true
					}
				}
				if hasThink && hasText && hasTool {
					foundMergedThinkingAndTool = true
				}
			}
		case agent.EventToolExecutionEnd:
			toolEnds++
		}
	}
	if userMsgs != 1 || asstMsgs != 2 || toolEnds != 1 || !foundMergedThinkingAndTool {
		t.Fatalf("unexpected counts user=%d asst=%d toolEnds=%d merged=%v", userMsgs, asstMsgs, toolEnds, foundMergedThinkingAndTool)
	}
}

func TestParseCodex(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"timestamp":"2026-09-22T16:46:01.188Z","type":"session_meta","payload":{"id":"codex_1","cwd":"/work/demo","timestamp":"2026-09-22T16:45:56.605Z"}}`,
		`{"timestamp":"2026-09-22T16:46:01.958Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"<app-context>internal</app-context>"}]}}`,
		`{"timestamp":"2026-09-22T16:46:01.959Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context><cwd>/work/demo</cwd></environment_context>"}]}}`,
		`{"timestamp":"2026-09-22T16:46:02.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"List Go files in this repo"}]}}`,
		`{"timestamp":"2026-09-22T16:46:03.000Z","type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Scanning workspace files"}]}}`,
		`{"timestamp":"2026-09-22T16:46:04.000Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"call_1","name":"exec","input":"ls -la"}}`,
		`{"timestamp":"2026-09-22T16:46:05.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_1","output":[{"type":"input_text","text":"main.go\ngo.mod"}]}}`,
		`{"timestamp":"2026-09-22T16:46:06.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Found main.go and go.mod."}]}}`,
	}, "\n")

	conv, err := Parse(SourceAuto, []byte(jsonl), "")
	if err != nil {
		t.Fatalf("Parse Codex failed: %v", err)
	}
	if conv.Source != SourceCodex {
		t.Fatalf("expected codex, got %q", conv.Source)
	}
	if conv.Session.Title != "List Go files in this repo" {
		t.Fatalf("unexpected title: %q", conv.Session.Title)
	}
	if conv.Session.WorkspacePath != "/work/demo" {
		t.Fatalf("unexpected cwd: %q", conv.Session.WorkspacePath)
	}

	var userCount, toolEndCount int
	var hasThinking bool
	for _, ev := range conv.Events {
		if ev.EventType == string(agent.EventMessageEnd) {
			var p struct {
				Message ai.Message `json:"message"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			if p.Message.Role == ai.RoleUser {
				userCount++
			}
			for _, blk := range p.Message.Content {
				if blk.Type == ai.BlockThinking && strings.Contains(blk.Thinking, "Scanning workspace") {
					hasThinking = true
				}
			}
		}
		if ev.EventType == string(agent.EventToolExecutionEnd) {
			toolEndCount++
		}
	}
	if userCount != 1 {
		t.Fatalf("expected 1 real user message (injected context filtered), got %d", userCount)
	}
	if toolEndCount != 1 || !hasThinking {
		t.Fatalf("expected toolEnd=1 and reasoning summary, got toolEnd=%d hasThinking=%v", toolEndCount, hasThinking)
	}
}

func TestParsePiWithBranchResolution(t *testing.T) {
	// Tree: m1 (user) -> m2 (abandoned branch assistant)
	//                 -> m3 (active branch assistant with toolCall) -> m4 (toolResult) -> m5 (final answer)
	jsonl := strings.Join([]string{
		`{"type":"session","version":3,"id":"pi_1","timestamp":"2026-09-23T02:24:10.176Z","cwd":"/work/pi-proj"}`,
		`{"type":"model_change","id":"mc1","parentId":null,"timestamp":"2026-09-23T02:24:10.211Z","provider":"openai","modelId":"gpt-5"}`,
		`{"type":"message","id":"sys1","parentId":"mc1","timestamp":"2026-09-23T02:24:10.250Z","message":{"role":"system","content":"system prompt"}}`,
		`{"type":"message","id":"m1","parentId":"sys1","timestamp":"2026-09-23T02:24:11.000Z","message":{"role":"user","content":[{"type":"text","text":"Check git status"}]}}`,
		`{"type":"message","id":"m2_abandoned","parentId":"m1","timestamp":"2026-09-23T02:24:12.000Z","message":{"role":"assistant","content":[{"type":"text","text":"ABANDONED_BRANCH_TEXT"}]}}`,
		`{"type":"message","id":"m3","parentId":"m1","timestamp":"2026-09-23T02:24:13.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Running git status"},{"type":"toolCall","id":"tc_1","name":"bash","arguments":{"command":"git status"}}]}}`,
		`{"type":"message","id":"m4","parentId":"m3","timestamp":"2026-09-23T02:24:14.000Z","message":{"role":"toolResult","toolCallId":"tc_1","toolName":"bash","content":[{"type":"text","text":"On branch main"}]}}`,
		`{"type":"message","id":"m5","parentId":"m4","timestamp":"2026-09-23T02:24:15.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Working tree is clean."}]}}`,
		`{"type":"session_info","id":"si1","parentId":"m5","timestamp":"2026-09-23T02:24:16.000Z","name":"Git Status Check"}`,
	}, "\n")

	conv, err := Parse(SourceAuto, []byte(jsonl), "")
	if err != nil {
		t.Fatalf("Parse Pi failed: %v", err)
	}
	if conv.Source != SourcePi {
		t.Fatalf("expected pi, got %q", conv.Source)
	}
	if conv.Session.Title != "Git Status Check" {
		t.Fatalf("expected custom session_info title, got %q", conv.Session.Title)
	}
	if conv.Session.WorkspacePath != "/work/pi-proj" {
		t.Fatalf("expected /work/pi-proj, got %q", conv.Session.WorkspacePath)
	}
	for _, ev := range conv.Events {
		if strings.Contains(string(ev.Payload), "ABANDONED_BRANCH_TEXT") {
			t.Fatalf("abandoned Pi branch should not appear in resolved linear events")
		}
	}
}

func TestDiscoverAndReadExternalSessions(t *testing.T) {
	home := t.TempDir()

	// Create Claude session + subagent file (subagent should be ignored by discovery)
	claudeProj := filepath.Join(home, ".claude", "projects", "-tmp-repo")
	if err := os.MkdirAll(filepath.Join(claudeProj, "subagents"), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeFile := filepath.Join(claudeProj, "1111-2222.jsonl")
	_ = os.WriteFile(claudeFile, []byte(`{"type":"user","sessionId":"1111-2222","cwd":"/tmp/repo","timestamp":"2026-09-25T10:00:00Z","message":{"role":"user","content":"Hello Claude"}}`+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(claudeProj, "subagents", "agent-1.jsonl"), []byte(`{"type":"user","sessionId":"sub","cwd":"/tmp/repo","timestamp":"2026-09-25T10:00:00Z","message":{"role":"user","content":"Subagent"}}`+"\n"), 0o644)

	// Create Codex session + session_index.jsonl
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "09", "25")
	_ = os.MkdirAll(codexDir, 0o755)
	codexFile := filepath.Join(codexDir, "rollout-1.jsonl")
	_ = os.WriteFile(codexFile, []byte(
		`{"timestamp":"2026-09-25T11:00:00Z","type":"session_meta","payload":{"id":"codex-id-1","cwd":"/tmp/codex"}}`+"\n"+
			`{"timestamp":"2026-09-25T11:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Hello Codex"}]}}`+"\n",
	), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".codex", "session_index.jsonl"), []byte(`{"id":"codex-id-1","thread_name":"Indexed Codex Title"}`+"\n"), 0o644)

	// Create Pi session
	piDir := filepath.Join(home, ".pi", "agent", "sessions", "--tmp-pi--")
	_ = os.MkdirAll(piDir, 0o755)
	piFile := filepath.Join(piDir, "2026-09-25_pi1.jsonl")
	_ = os.WriteFile(piFile, []byte(
		`{"type":"session","version":3,"id":"pi-id-1","timestamp":"2026-09-25T12:00:00Z","cwd":"/tmp/pi"}`+"\n"+
			`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-09-25T12:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Hello Pi"}]}}`+"\n",
	), 0o644)

	found := Discover(DiscoverOptions{HomeDir: home})
	if len(found) != 3 {
		t.Fatalf("expected 3 discovered sessions (claude, codex, pi), got %d: %+v", len(found), found)
	}
	// Sorted newest first: Pi (12:00) -> Codex (11:00) -> Claude (10:00)
	if found[0].Source != SourcePi || found[1].Source != SourceCodex || found[2].Source != SourceClaude {
		t.Fatalf("unexpected ordering: %+v", found)
	}
	if found[1].Title != "Indexed Codex Title" {
		t.Fatalf("expected Codex index title, got %q", found[1].Title)
	}

	// ReadExternalSession works for valid file and rejects arbitrary outside paths.
	conv, err := ReadExternalSession(home, SourceCodex, codexFile)
	if err != nil {
		t.Fatalf("ReadExternalSession failed: %v", err)
	}
	if conv.Session.Title != "Indexed Codex Title" {
		t.Fatalf("expected indexed title on ReadExternalSession, got %q", conv.Session.Title)
	}

	outside := filepath.Join(home, "secret.jsonl")
	_ = os.WriteFile(outside, []byte(`{"type":"user"}`), 0o644)
	if _, err := ReadExternalSession(home, SourceAuto, outside); err == nil {
		t.Fatalf("expected error reading file outside allowed agent directories")
	}
}

func TestDiscoverAndReadZCodeSQLiteAndJSON(t *testing.T) {
	home := t.TempDir()
	dbDir := filepath.Join(home, ".zcode", "cli", "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dbDir, "db.sqlite")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	ddl := `
		CREATE TABLE session (
			id text primary key,
			parent_id text,
			directory text,
			path text,
			owner_project_path text,
			title text,
			time_created integer,
			time_updated integer,
			time_archived integer,
			time_deleted integer
		);
		CREATE TABLE message (
			id text primary key,
			session_id text not null,
			time_created integer not null,
			time_updated integer not null,
			data text not null,
			sequence integer
		);
		CREATE TABLE part (
			id text primary key,
			message_id text not null,
			session_id text not null,
			time_created integer not null,
			time_updated integer not null,
			data text not null,
			sequence integer
		);
	`
	if _, err := db.Exec(ddl); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	// Insert root session, deleted session, and child subagent session
	_, err = db.Exec(`INSERT INTO session (id, parent_id, directory, title, time_created, time_updated) VALUES
		('sess_z1', NULL, '/work/zproj', 'ZCode Lyrics Search', 1794327635617, 1794327737165),
		('sess_child', 'sess_z1', '/work/zproj', 'Subagent child', 1794327635617, 1794327737165),
		('sess_del', NULL, '/work/zproj', 'Deleted', 1794327635617, 1794327737165)`)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(`UPDATE session SET time_deleted = 1794327800000 WHERE id = 'sess_del'`)

	// Insert real user message, synthetic hidden user reminder, and assistant message with reasoning + tool + text
	_, err = db.Exec(`INSERT INTO message (id, session_id, time_created, time_updated, data, sequence) VALUES
		('m_u1', 'sess_z1', 1794327635655, 1794327635655, '{"role":"user","model":{"providerID":"glm","modelID":"GLM-5.3-Flash"},"semantics":{"origin":"real_user","uiVisibility":"visible"}}', 0),
		('m_syn', 'sess_z1', 1794327635660, 1794327635660, '{"role":"user","synthetic":true,"visibility":"model-only","semantics":{"origin":"agent_runtime","uiVisibility":"hidden"}}', 1),
		('m_a1', 'sess_z1', 1794327635680, 1794327667433, '{"role":"assistant","modelId":"GLM-5.3-Flash","semantics":{"origin":"agent_runtime","uiVisibility":"visible"}}', 2)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data, sequence) VALUES
		('p1', 'm_u1', 'sess_z1', 1794327635655, 1794327635655, '{"type":"text","text":"Find Uptown Funk lyrics"}', 0),
		('p2', 'm_syn', 'sess_z1', 1794327635660, 1794327635660, '{"type":"text","text":"HIDDEN_SYSTEM_REMINDER"}', 0),
		('p3', 'm_a1', 'sess_z1', 1794327635680, 1794327649370, '{"type":"reasoning","text":"Searching web for lyrics"}', 0),
		('p4', 'm_a1', 'sess_z1', 1794327649385, 1794327666644, '{"type":"tool","callID":"call_ws_1","tool":"WebSearch","state":{"status":"completed","input":{"query":"Uptown Funk"},"output":"Found lyrics!"}}', 1),
		('p5', 'm_a1', 'sess_z1', 1794327667000, 1794327667433, '{"type":"text","text":"Here are the lyrics."}', 2)`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// Discover should return only sess_z1 (excluding child and deleted sessions)
	found := Discover(DiscoverOptions{HomeDir: home, Source: SourceZCode})
	if len(found) != 1 {
		t.Fatalf("expected 1 ZCode session, got %d: %+v", len(found), found)
	}
	if found[0].Source != SourceZCode || found[0].Title != "ZCode Lyrics Search" || found[0].WorkspacePath != "/work/zproj" || found[0].Model != "GLM-5.3-Flash" || found[0].MessageCount != 2 {
		t.Fatalf("unexpected ZCode discovered session: %+v", found[0])
	}

	// ReadExternalSession should convert cleanly and omit hidden synthetic reminders
	conv, err := ReadExternalSession(home, SourceZCode, found[0].FilePath)
	if err != nil {
		t.Fatalf("ReadExternalSession ZCode failed: %v", err)
	}
	if conv.Session.Title != "ZCode Lyrics Search" || conv.Session.WorkspacePath != "/work/zproj" {
		t.Fatalf("unexpected converted ZCode session: %+v", conv.Session)
	}
	var hasThink, hasToolEnd, hasAnswer bool
	for _, ev := range conv.Events {
		if strings.Contains(string(ev.Payload), "HIDDEN_SYSTEM_REMINDER") {
			t.Fatalf("synthetic hidden reminder should have been filtered out")
		}
		if ev.EventType == string(agent.EventMessageEnd) {
			var p struct {
				Message ai.Message `json:"message"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			for _, blk := range p.Message.Content {
				if blk.Type == ai.BlockThinking && strings.Contains(blk.Thinking, "Searching web") {
					hasThink = true
				}
				if blk.Type == ai.BlockText && strings.Contains(blk.Text, "Here are the lyrics.") {
					hasAnswer = true
				}
			}
		}
		if ev.EventType == string(agent.EventToolExecutionEnd) {
			hasToolEnd = true
		}
	}
	if !hasThink || !hasToolEnd || !hasAnswer {
		t.Fatalf("missing expected ZCode content: think=%v toolEnd=%v answer=%v", hasThink, hasToolEnd, hasAnswer)
	}

	// Reject locator missing #<session_id>
	if _, err := ReadExternalSession(home, SourceZCode, dbPath); err == nil {
		t.Fatalf("expected error when ZCode locator omits #<session_id>")
	}

	// Also verify ZCode JSON export file parsing
	jsonExport := `{
		"info": {"id":"sess_exp1","title":"Exported ZCode","directory":"/work/zexp"},
		"messages": [
			{"info":{"role":"user","time":{"created":1794327635655}},"parts":[{"type":"text","text":"Hello ZCode"}]},
			{"info":{"role":"assistant","modelId":"GLM-5.3-Flash","time":{"created":1794327636000}},"parts":[{"type":"text","text":"Hello back!"}]}
		]
	}`
	convJSON, err := Parse(SourceAuto, []byte(jsonExport), "")
	if err != nil {
		t.Fatalf("Parse ZCode JSON failed: %v", err)
	}
	if convJSON.Source != SourceZCode || convJSON.Session.Title != "Exported ZCode" || convJSON.Session.WorkspacePath != "/work/zexp" {
		t.Fatalf("unexpected ZCode JSON conversion: %+v", convJSON)
	}
}
