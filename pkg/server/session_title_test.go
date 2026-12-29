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

	prov, pid, mid, meta, err := srv.resolveTitleModel(ctx, "", "")
	if err != nil || prov == nil {
		t.Fatalf("resolveTitleModel failed: err=%v", err)
	}
	if pid != "mp" || mid != "deepseek-chat" || meta == nil {
		t.Fatalf("got (%q, %q, meta=%v), want (mp, deepseek-chat, non-nil)", pid, mid, meta)
	}

	// ACP provider ids are never chosen for title generation.
	_, pid2, _, _, err := srv.resolveTitleModel(ctx, "acp:agy", "gemini-neon")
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
	if stub.lastReq == nil || stub.lastReq.MaxOutputTokens != 2048 {
		t.Fatalf("expected reasoning-safe max_tokens=2048, got %+v", stub.lastReq)
	}

	// Inline <think>...</think> tags emitted by local/reasoning models must be stripped cleanly.
	if cleaned := cleanGeneratedSessionTitle("<think>\nAnalyzing the conversation...\n</think>\n「登录鉴权重构」"); cleaned != "登录鉴权重构" {
		t.Fatalf("cleanGeneratedSessionTitle stripped think = %q, want %q", cleaned, "登录鉴权重构")
	}

	// resolveTitleThinkingEffort prefers off/none/minimal/low when declared by a reasoning model.
	if eff := resolveTitleThinkingEffort(&ai.ModelMeta{ReasoningMap: map[string]string{"off": "none"}}); eff != "off" {
		t.Fatalf("effort with off map = %q, want off", eff)
	}
	if eff := resolveTitleThinkingEffort(&ai.ModelMeta{ReasoningLevels: []string{"low", "medium", "high"}}); eff != "low" {
		t.Fatalf("effort with low..high = %q, want low", eff)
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

func TestSessionTitle_RealWireProviders_DeepSeekQwenAnthropicOpenAI(t *testing.T) {
	t.Run("deepseek_reasoning_content_stream", func(t *testing.T) {
		var captured map[string]any
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&captured)
			w.Header().Set("Content-Type", "text/event-stream")
			// Simulate DeepSeek emitting >100 tokens of reasoning_content before the short title.
			chunks := []string{
				`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"用户想给对话起一个简洁的中文标题。我们先分析核心议题：优化 Plan 审批卡片和自动重命名。"}}]}`,
				`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"reasoning_content":"控制在14字以内，不要标点和引号。"}}]}`,
				`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"content":"Plan 审批与"}}]}`,
				`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"content":"自动重命名优化"}}]}`,
				`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`data: [DONE]`,
			}
			for _, line := range chunks {
				_, _ = w.Write([]byte(line + "\n\n"))
			}
		}))
		defer upstream.Close()

		srv, st := newTestTitleServer(t)
		ctx := context.Background()
		_ = st.UpsertProvider(ctx, store.ProviderRecord{
			ID: "mp", Name: "MP", Driver: ai.DriverOpenAIChat, BaseURL: upstream.URL + "/v1", APIKey: "sk-test", Enabled: true,
		})
		_ = st.UpsertModelsBatch(ctx, []ai.ModelMeta{
			{ID: "deepseek-reasoner", ProviderID: "mp", DisplayName: "DeepSeek", SupportsReasoning: true},
		}, true)
		prefs, _ := st.GetUserPreferences(ctx)
		prefs.TitleProviderID = "mp"
		prefs.TitleModelID = "deepseek-reasoner"
		_ = st.SaveUserPreferences(ctx, prefs)

		seedTitleSessionEvents(t, st, store.SessionRecord{
			ID: "sess_ds_wire", RunnerID: "run_1", Title: "原始长标题", ProviderID: "acp:agy", ModelID: "gemini-neon",
		}, "帮我优化 Plan 审批卡片并加上 AI 自动重命名", "已完成两项功能。", 1)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/sess_ds_wire/ai-rename", bytes.NewBufferString(`{}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("DeepSeek ai-rename failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp aiRenameSessionResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Title != "Plan 审批与自动重命名优化" {
			t.Fatalf("got title=%q, want %q", resp.Title, "Plan 审批与自动重命名优化")
		}
		if captured["reasoning_effort"] != "low" {
			t.Fatalf("expected DeepSeek reasoning_effort=low, got %v", captured["reasoning_effort"])
		}
		if maxTok, _ := captured["max_tokens"].(float64); maxTok != 2048 {
			t.Fatalf("expected max_tokens=2048, got %v", captured["max_tokens"])
		}
	})

	t.Run("local_qwen_inline_think_tags", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			chunks := []string{
				`data: {"id":"cmpl-2","choices":[{"index":0,"delta":{"role":"assistant","content":"<think>\n先思考一下标题...\n</think>\n"}}]}`,
				`data: {"id":"cmpl-2","choices":[{"index":0,"delta":{"content":"最近模型快捷切换设计"}}]}`,
				`data: {"id":"cmpl-2","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`data: [DONE]`,
			}
			for _, line := range chunks {
				_, _ = w.Write([]byte(line + "\n\n"))
			}
		}))
		defer upstream.Close()

		srv, st := newTestTitleServer(t)
		ctx := context.Background()
		_ = st.UpsertProvider(ctx, store.ProviderRecord{
			ID: "local", Name: "Local", Driver: ai.DriverOpenAIChat, BaseURL: upstream.URL + "/v1", Enabled: true,
		})
		_ = st.UpsertModelsBatch(ctx, []ai.ModelMeta{
			{ID: "qwen3-14b", ProviderID: "local", DisplayName: "Qwen3 14B"},
		}, true)
		prefs, _ := st.GetUserPreferences(ctx)
		prefs.TitleProviderID = "local"
		prefs.TitleModelID = "qwen3-14b"
		_ = st.SaveUserPreferences(ctx, prefs)

		seedTitleSessionEvents(t, st, store.SessionRecord{
			ID: "sess_qwen_wire", RunnerID: "run_1", Title: "草稿", ProviderID: "local", ModelID: "qwen3-14b",
		}, "设计一个最近使用模型的快捷切换区", "已给出方案。", 1)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/sess_qwen_wire/ai-rename", bytes.NewBufferString(`{}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Local Qwen ai-rename failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp aiRenameSessionResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Title != "最近模型快捷切换设计" {
			t.Fatalf("got title=%q, want %q", resp.Title, "最近模型快捷切换设计")
		}
	})

	t.Run("anthropic_disables_thinking_for_title", func(t *testing.T) {
		var captured map[string]any
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&captured)
			w.Header().Set("Content-Type", "text/event-stream")
			lines := []string{
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":120}}}\n\n",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Fix Plan Mode Approval\"}}\n\n",
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":6}}\n\n",
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
			}
			for _, l := range lines {
				_, _ = w.Write([]byte(l))
			}
		}))
		defer upstream.Close()

		srv, st := newTestTitleServer(t)
		ctx := context.Background()
		_ = st.UpsertProvider(ctx, store.ProviderRecord{
			ID: "anthropic", Name: "Anthropic", Driver: ai.DriverAnthropic, BaseURL: upstream.URL + "/v1", APIKey: "sk-ant", Enabled: true,
		})
		_ = st.UpsertModelsBatch(ctx, []ai.ModelMeta{
			{ID: "claude-sonnet-4-5", ProviderID: "anthropic", DisplayName: "Claude Sonnet 4.5", SupportsReasoning: true},
		}, true)
		prefs, _ := st.GetUserPreferences(ctx)
		prefs.TitleProviderID = "anthropic"
		prefs.TitleModelID = "claude-sonnet-4-5"
		_ = st.SaveUserPreferences(ctx, prefs)

		seedTitleSessionEvents(t, st, store.SessionRecord{
			ID: "sess_ant_wire", RunnerID: "run_1", Title: "Fix plan approval", ProviderID: "anthropic", ModelID: "claude-sonnet-4-5",
		}, "Fix plan mode approval card height and restoration", "Updated plan approval card.", 1)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/sess_ant_wire/ai-rename", bytes.NewBufferString(`{}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Anthropic ai-rename failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp aiRenameSessionResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Title != "Fix Plan Mode Approval" {
			t.Fatalf("got title=%q, want %q", resp.Title, "Fix Plan Mode Approval")
		}
		if _, hasThinking := captured["thinking"]; hasThinking {
			t.Fatalf("expected thinking disabled for Claude title generation, got %v", captured["thinking"])
		}
	})

	t.Run("openai_responses_stream_with_reasoning_off", func(t *testing.T) {
		var captured map[string]any
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&captured)
			w.Header().Set("Content-Type", "text/event-stream")
			lines := []string{
				"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"AI 会话标题\"}\n\n",
				"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"自动重命名\"}\n\n",
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"AI 会话标题自动重命名\"}]}],\"usage\":{\"input_tokens\":100,\"output_tokens\":8}}}\n\n",
			}
			for _, l := range lines {
				_, _ = w.Write([]byte(l))
			}
		}))
		defer upstream.Close()

		srv, st := newTestTitleServer(t)
		ctx := context.Background()
		_ = st.UpsertProvider(ctx, store.ProviderRecord{
			ID: "openai", Name: "OpenAI", Driver: ai.DriverOpenAIResponses, BaseURL: upstream.URL + "/v1", APIKey: "sk-oa", Enabled: true,
		})
		_ = st.UpsertModelsBatch(ctx, []ai.ModelMeta{
			{ID: "gpt-5-mini", ProviderID: "openai", DisplayName: "GPT-5 mini", SupportsReasoning: true, ReasoningMap: map[string]string{"off": "none"}},
		}, true)
		prefs, _ := st.GetUserPreferences(ctx)
		prefs.TitleProviderID = "openai"
		prefs.TitleModelID = "gpt-5-mini"
		_ = st.SaveUserPreferences(ctx, prefs)

		seedTitleSessionEvents(t, st, store.SessionRecord{
			ID: "sess_oa_wire", RunnerID: "run_1", Title: "AI重命名", ProviderID: "openai", ModelID: "gpt-5-mini",
		}, "实现 AI 自动与手动重命名功能", "已完成实现。", 1)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/sess_oa_wire/ai-rename", bytes.NewBufferString(`{}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("OpenAI Responses ai-rename failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp aiRenameSessionResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Title != "AI 会话标题自动重命名" {
			t.Fatalf("got title=%q, want %q", resp.Title, "AI 会话标题自动重命名")
		}
		reasoningObj, _ := captured["reasoning"].(map[string]any)
		if reasoningObj == nil || reasoningObj["effort"] != "none" {
			t.Fatalf("expected reasoning.effort=none via ReasoningMap off, got %v", captured["reasoning"])
		}
	})
}
