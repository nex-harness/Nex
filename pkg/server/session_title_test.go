package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

type stubTitleProvider struct {
	mu          sync.Mutex
	reply       string
	lastReq     *ai.StreamRequest
	callCount   int
	callWaitCh  chan struct{}
	blockUntil  chan struct{}
}

func (p *stubTitleProvider) Driver() ai.Driver { return ai.DriverOpenAIChat }

func (p *stubTitleProvider) Stream(_ context.Context, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	p.mu.Lock()
	p.lastReq = req
	p.callCount++
	waitCh := p.callWaitCh
	blockCh := p.blockUntil
	reply := p.reply
	p.mu.Unlock()

	if waitCh != nil {
		select {
		case waitCh <- struct{}{}:
		default:
		}
	}
	if blockCh != nil {
		<-blockCh
	}

	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: reply}
	msg := ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock(reply)}}
	ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: &msg, StopReason: ai.StopReasonEndTurn}
	close(ch)
	return ch, nil
}

func newTestTitleServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "nex.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	return srv, st
}

func seedTitleSessionEvents(t *testing.T, st *store.Store, sess store.SessionRecord, userText, assistantText string, agentEnds int) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.CreateOrUpdateSession(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	userPayload, _ := json.Marshal(map[string]any{
		"type": "message_end",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": userText}},
		},
	})
	assistantPayload, _ := json.Marshal(map[string]any{
		"type": "message_end",
		"message": map[string]any{
			"role": "assistant",
			"content": []map[string]any{
				{"type": "thinking", "thinking": "internal chain of thought should be ignored"},
				{"type": "text", "text": assistantText},
			},
		},
	})
	_, _ = st.AppendSessionEvent(ctx, store.SessionEvent{SessionID: sess.ID, TurnIdx: 1, EventType: "message_end", Payload: userPayload}, false)
	_, _ = st.AppendSessionEvent(ctx, store.SessionEvent{SessionID: sess.ID, TurnIdx: 1, EventType: "message_end", Payload: assistantPayload}, false)
	for i := 0; i < agentEnds; i++ {
		_, _ = st.AppendSessionEvent(ctx, store.SessionEvent{
			SessionID: sess.ID,
			TurnIdx:   i + 1,
			EventType: "agent_end",
			Payload:   json.RawMessage(`{"type":"agent_end"}`),
		}, false)
	}
}

func TestSessionTitle_ResolveDedicatedModelAndSkipACP(t *testing.T) {
	srv, st := newTestTitleServer(t)
	ctx := context.Background()

	_ = st.UpsertProvider(ctx, store.ProviderRecord{
		ID: "mp", Name: "MP", Driver: ai.DriverOpenAIChat, BaseURL: "https://mp.example.com/v1", APIKey: "sk-mp", Enabled: true,
	})
	_ = st.UpsertModelsBatch(ctx, []ai.ModelMeta{
		{ID: "deepseek-chat", ProviderID: "mp", DisplayName: "DeepSeek"},
	}, true)
	_ = st.UpsertProvider(ctx, store.ProviderRecord{
		ID: "openai", Name: "OpenAI", Driver: ai.DriverOpenAIResponses, BaseURL: "https://api.openai.com/v1", APIKey: "sk-oa", Enabled: true,
	})
	_ = st.UpsertModelsBatch(ctx, []ai.ModelMeta{
		{ID: "gpt-5-mini", ProviderID: "openai", DisplayName: "GPT-5 mini"},
	}, true)

	prefs, _ := st.GetUserPreferences(ctx)
	prefs.TitleProviderID = "mp"
	prefs.TitleModelID = "deepseek-chat"
	_ = st.SaveUserPreferences(ctx, prefs)

	prov, pid, mid, err := srv.resolveTitleModel(ctx, "", "")
	if err != nil || prov == nil {
		t.Fatalf("resolveTitleModel failed: err=%v", err)
	}
	if pid != "mp" || mid != "deepseek-chat" {
		t.Fatalf("got (%q, %q), want (mp, deepseek-chat)", pid, mid)
	}

	// ACP provider ids are never chosen for title generation.
	_, pid2, _, err := srv.resolveTitleModel(ctx, "acp:agy", "gemini-neon")
	if err != nil || pid2 == "acp:agy" {
		t.Fatalf("expected fallback to API provider, got pid=%q err=%v", pid2, err)
	}
}

func TestSessionTitle_ManualAIRenameEndpoint(t *testing.T) {
	srv, st := newTestTitleServer(t)
	stub := &stubTitleProvider{reply: "「登录模块 JWT 鉴权重构」"}
	srv.titleProviderOverride = func(_ context.Context, _, _ string) (ai.Provider, string, string, error) {
		return stub, "mp", "deepseek-chat", nil
	}

	seedTitleSessionEvents(t, st, store.SessionRecord{
		ID:         "sess_manual_1",
		RunnerID:   "run_1",
		Title:      "帮我看看登录模块为什么鉴权失败然后顺便重构一下",
		ProviderID: "acp:agy",
		ModelID:    "gemini-neon",
	}, "帮我看看登录模块为什么鉴权失败，顺便改成 JWT", "已定位到 cookie 过期问题，建议切换为 JWT 刷新令牌。", 1)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/sess_manual_1/ai-rename", bytes.NewBufferString(`{}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	var resp aiRenameSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Title != "「登录模块 JWT 鉴权重构」" && resp.Title != "登录模块 JWT 鉴权重构" {
		t.Fatalf("unexpected title: %q", resp.Title)
	}
	if resp.ProviderID != "mp" || resp.ModelID != "deepseek-chat" {
		t.Fatalf("unexpected model info: %+v", resp)
	}

	got, err := st.GetSession(context.Background(), "sess_manual_1")
	if err != nil || got.Title != resp.Title {
		t.Fatalf("persisted title = %q, want %q (err=%v)", got.Title, resp.Title, err)
	}
	if stub.lastReq == nil || stub.lastReq.ThinkingEffort != "" || stub.lastReq.MaxOutputTokens != 48 {
		t.Fatalf("expected lightweight request with thinking off & max_tokens=48, got %+v", stub.lastReq)
	}
}

func TestSessionTitle_AutoRenameOnFirstTurnForACPSessionAndRespectsGuards(t *testing.T) {
	srv, st := newTestTitleServer(t)
	ctx := context.Background()

	// 1. Works for ACP sessions on first agent_end when TitleAutoRename is enabled.
	called := make(chan struct{}, 2)
	stub := &stubTitleProvider{reply: `"Plan 审批卡片重构。"`, callWaitCh: called}
	srv.titleProviderOverride = func(_ context.Context, _, _ string) (ai.Provider, string, string, error) {
		return stub, "mp", "deepseek-chat", nil
	}
	seedTitleSessionEvents(t, st, store.SessionRecord{
		ID:         "sess_acp_auto",
		RunnerID:   "run_1",
		Title:      "这个 Plan 的进入退出倒是没问题就是审批有点问题",
		ProviderID: "acp:agy",
		ModelID:    "gemini-neon",
	}, "这个 Plan 的进入退出倒是没问题，审批应该和 ask question 一样", "好的，我将把 Plan 审批改造为底部卡片。", 1)

	srv.maybeAutoRenameSessionAsync("sess_acp_auto", "run_1")

	select {
	case <-called:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto-rename LLM call")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sess, _ := st.GetSession(ctx, "sess_acp_auto")
		if sess != nil && sess.Title == "Plan 审批卡片重构" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	got, _ := st.GetSession(ctx, "sess_acp_auto")
	if got.Title != "Plan 审批卡片重构" {
		t.Fatalf("auto-renamed title = %q, want %q", got.Title, "Plan 审批卡片重构")
	}

	// 2. Respects TitleAutoRename = false.
	prefs, _ := st.GetUserPreferences(ctx)
	prefs.TitleAutoRename = false
	_ = st.SaveUserPreferences(ctx, prefs)
	seedTitleSessionEvents(t, st, store.SessionRecord{
		ID:         "sess_disabled",
		RunnerID:   "run_1",
		Title:      "Original Title",
		ProviderID: "mp",
		ModelID:    "deepseek-chat",
	}, "请帮我优化数据库索引", "已分析索引方案。", 1)
	srv.maybeAutoRenameSessionAsync("sess_disabled", "run_1")
	time.Sleep(80 * time.Millisecond)
	stub.mu.Lock()
	callsAfterDisabled := stub.callCount
	stub.mu.Unlock()
	if callsAfterDisabled != 1 {
		t.Fatalf("expected no LLM call when title_auto_rename=false, got callCount=%d", callsAfterDisabled)
	}

	// 3. Re-enable and verify manual rename race guard prevents overwriting user's manual title.
	prefs.TitleAutoRename = true
	_ = st.SaveUserPreferences(ctx, prefs)
	blockCh := make(chan struct{})
	raceCalled := make(chan struct{}, 1)
	raceStub := &stubTitleProvider{reply: "AI 覆盖标题", callWaitCh: raceCalled, blockUntil: blockCh}
	srv.titleProviderOverride = func(_ context.Context, _, _ string) (ai.Provider, string, string, error) {
		return raceStub, "mp", "deepseek-chat", nil
	}
	seedTitleSessionEvents(t, st, store.SessionRecord{
		ID:         "sess_race",
		RunnerID:   "run_1",
		Title:      "Initial Prompt Title",
		ProviderID: "mp",
		ModelID:    "deepseek-chat",
	}, "请帮我排查线上 OOM 问题", "正在分析 heap profile。", 1)

	srv.maybeAutoRenameSessionAsync("sess_race", "run_1")
	<-raceCalled

	// User manually renames while AI rename is in flight.
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/sessions/sess_race", bytes.NewBufferString(`{"title":"我的手动标题"}`))
	putRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("manual rename failed: %d", putRec.Code)
	}
	close(blockCh)
	time.Sleep(80 * time.Millisecond)

	raceSess, _ := st.GetSession(ctx, "sess_race")
	if raceSess.Title != "我的手动标题" {
		t.Fatalf("auto-rename clobbered manual title: got %q, want %q", raceSess.Title, "我的手动标题")
	}
}
