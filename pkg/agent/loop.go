package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/store"
)

// LoopConfig configures an Agent Loop instance for a session.
type LoopConfig struct {
	SessionID                  string
	RunnerID                   string
	ProviderID                 string
	Model                      string
	Provider                   ai.Provider
	WorkDir                    string
	SystemPrompt               string
	SystemSections             []ai.SystemSection
	ThinkingEffort             ai.ThinkingEffort
	ReasoningLevels            []string
	ReasoningMap               map[string]string
	MaxOutputTokens            int
	MaxTurns                   int
	ContextWindow              int
	AutoCompactThresholdPct    int // 0 => default (80%)
	InitialObservedInputTokens int // optional seed from latest real provider telemetry
	Pricing                    ai.ModelPricing
	PermissionMode             PermissionMode
	TriggerSource              string        // "chat" | "subagent" | "cron"
	MaxRetries                 int           // 0 defaults to 3; <0 disables retries
	RetryBaseDelay             time.Duration // backoff base duration
	StreamIdleTimeout          time.Duration // 0 defaults to DefaultStreamIdleTimeout (90s); <0 disables idle watchdog
	DisableAutoCompact         bool
	SuppressAgentLifecycle     bool // when true, outer orchestrator (e.g., RunGoal) emits EventAgentStart/EventAgentEnd
	Tools                      []tools.Tool
	Approver                   Approver
	ApprovalGrants             ApprovalGrants // optional: skips repeat prompts for already-approved directories
	Hooks                      Hooks
	Store                      *store.Store
	OnEvent                    EventSink
}

// ToolProvider is implemented by tools (e.g. an MCP tool_search tool) that expose
// additional tools dynamically mid-run. Discovered from LoopConfig.Tools at
// construction; DynamicTools is consulted when building each request and when
// resolving tool calls, so dynamically provided tools behave as first-class tools.
// Implementations must be safe for concurrent use.
type ToolProvider interface {
	DynamicTools() []tools.Tool
}

// DeferredToolResolver is optionally implemented by a ToolProvider (such as the
// unified tool_search tool) to resolve a session-authorized deferred tool by
// exact name if invoked directly, promoting it into DynamicTools for later turns.
type DeferredToolResolver interface {
	ResolveDeferredTool(name string) (tools.Tool, bool)
}

// Loop implements the pi-agent-style stateful Agent Loop with Steer and FollowUp control queues.
type Loop struct {
	cfg           LoopConfig
	toolMap       map[string]tools.Tool
	toolDefs      []ai.ToolDefinition
	toolProviders []ToolProvider

	mu                      sync.Mutex
	emitMu                  sync.Mutex
	permMu                  sync.RWMutex // guards cfg.PermissionMode, which may change mid-run
	messages                []ai.Message
	roundEvidence           []ai.Message // active only during a goal round, independent of compaction
	steerQ                  []ai.Message
	followUpQ               []ai.Message
	bgNotifications         []queuedBgNotification
	turnIdx                 int
	running                 bool
	cancelActiveTurn        context.CancelFunc
	lastObservedInputTokens int    // authoritative prompt token count reported by provider on latest turn
	lastObservedMsgCount    int    // len(l.messages) when lastObservedInputTokens was recorded
	repeatFailKey           string // loop breaker: key of the most recent identical failing tool call
	repeatFailCount         int    // loop breaker: consecutive failures with that key
}

type queuedBgNotification struct {
	taskID string
	msg    ai.Message
}

// NewLoop constructs an Agent Loop from cfg and optional initial conversation history.
func NewLoop(cfg LoopConfig, history []ai.Message) *Loop {
	if cfg.MaxTurns < 0 {
		cfg.MaxTurns = 0
	}
	if cfg.PermissionMode == "" {
		cfg.PermissionMode = PermissionInteractive
	}
	if cfg.TriggerSource == "" {
		cfg.TriggerSource = "chat"
	}

	tm := make(map[string]tools.Tool, len(cfg.Tools))
	defs := make([]ai.ToolDefinition, 0, len(cfg.Tools))
	for _, t := range cfg.Tools {
		tm[t.Name()] = t
		td := t.Definition()
		if td.Category == "" {
			td.Category = t.Category()
		}
		defs = append(defs, td)
	}

	msgs := make([]ai.Message, len(history))
	copy(msgs, history)

	l := &Loop{
		cfg:      cfg,
		toolMap:  tm,
		toolDefs: defs,
		messages: msgs,
	}
	for _, t := range cfg.Tools {
		if p, ok := t.(ToolProvider); ok {
			l.toolProviders = append(l.toolProviders, p)
		}
	}
	if cfg.InitialObservedInputTokens > 0 && len(msgs) > 0 {
		l.lastObservedInputTokens = cfg.InitialObservedInputTokens
		l.lastObservedMsgCount = len(msgs)
	}
	return l
}

// currentToolDefs merges the static tool definitions with every ToolProvider's
// current dynamic tools (deduplicated by name). Called when building requests
// and estimating context usage.
func (l *Loop) currentToolDefs() []ai.ToolDefinition {
	if len(l.toolProviders) == 0 {
		return l.toolDefs
	}
	seen := make(map[string]bool, len(l.toolDefs)+8)
	out := make([]ai.ToolDefinition, 0, len(l.toolDefs)+8)
	for _, td := range l.toolDefs {
		seen[td.Name] = true
		out = append(out, td)
	}
	for _, p := range l.toolProviders {
		for _, t := range p.DynamicTools() {
			if t == nil {
				continue
			}
			name := t.Name()
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			td := t.Definition()
			if td.Category == "" {
				td.Category = t.Category()
			}
			out = append(out, td)
		}
	}
	return out
}

// findTool resolves a tool by name from the static set first, then from every
// ToolProvider's dynamic tools, and finally via optional DeferredToolResolver.
func (l *Loop) findTool(name string) (tools.Tool, bool) {
	if t, ok := l.toolMap[name]; ok {
		return t, true
	}
	for _, p := range l.toolProviders {
		for _, t := range p.DynamicTools() {
			if t != nil && t.Name() == name {
				return t, true
			}
		}
	}
	for _, p := range l.toolProviders {
		if r, ok := p.(DeferredToolResolver); ok {
			if t, found := r.ResolveDeferredTool(name); found && t != nil {
				return t, true
			}
		}
	}
	return nil, false
}

// promoteDeferredTool asks any DeferredToolResolver provider to promote name into
// DynamicTools so the next LLM turn immediately sees its full tool schema.
func (l *Loop) promoteDeferredTool(name string) {
	if name == "" {
		return
	}
	if _, exists := l.toolMap[name]; exists {
		return
	}
	for _, p := range l.toolProviders {
		if r, ok := p.(DeferredToolResolver); ok {
			if _, found := r.ResolveDeferredTool(name); found {
				return
			}
		}
	}
}

// PermissionMode returns the permission mode applied to tool calls that have not
// started yet.
func (l *Loop) PermissionMode() PermissionMode {
	l.permMu.RLock()
	defer l.permMu.RUnlock()
	return l.cfg.PermissionMode
}

// SetPermissionMode changes the permission mode of an in-flight run. It is safe to
// call from another goroutine: the next tool call observes the new mode, so a user
// switching to full access mid-turn stops seeing approval prompts immediately.
func (l *Loop) SetPermissionMode(mode PermissionMode) {
	if strings.TrimSpace(string(mode)) == "" {
		return
	}
	l.permMu.Lock()
	l.cfg.PermissionMode = mode
	l.permMu.Unlock()
	if mode == PermissionPlan {
		l.promoteDeferredTool("exit_plan_mode")
	}
}

// WorkDir returns the current working directory used for tool execution.
func (l *Loop) WorkDir() string {
	l.permMu.RLock()
	defer l.permMu.RUnlock()
	return l.cfg.WorkDir
}

// SetWorkDir updates the working directory of an in-flight run (used by enter_worktree / exit_worktree).
func (l *Loop) SetWorkDir(dir string) {
	d := strings.TrimSpace(dir)
	if d == "" {
		return
	}
	l.permMu.Lock()
	l.cfg.WorkDir = d
	l.permMu.Unlock()
}

// Steer enqueues an immediate steering message, interrupting any active LLM stream
// as well as remaining queued tool calls in the current turn.
func (l *Loop) Steer(msg ai.Message) {
	l.mu.Lock()
	l.steerQ = append(l.steerQ, msg)
	cancel := l.cancelActiveTurn
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (l *Loop) hasPendingSteer() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.steerQ) > 0
}

// FollowUp enqueues a follow-up user message processed automatically when the agent finishes its current response.
func (l *Loop) FollowUp(msg ai.Message) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.followUpQ = append(l.followUpQ, msg)
}

// EnqueueBackgroundNotification queues an async background task completion/failure notice
// tagged by taskID so it can be delivered on the next turn boundary (or cancelled if the
// model already read/stopped the task via task_output/task_stop).
func (l *Loop) EnqueueBackgroundNotification(taskID string, msg ai.Message) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if taskID != "" {
		for i := range l.bgNotifications {
			if l.bgNotifications[i].taskID == taskID {
				l.bgNotifications[i].msg = msg
				return
			}
		}
	}
	l.bgNotifications = append(l.bgNotifications, queuedBgNotification{taskID: taskID, msg: msg})
}

// CancelBackgroundNotification removes any pending queued background notification for taskID
// (e.g. after task_output already observed the task's terminal status or task_stop cancelled it).
func (l *Loop) CancelBackgroundNotification(taskID string) bool {
	if taskID == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.bgNotifications[:0]
	removed := false
	for _, n := range l.bgNotifications {
		if n.taskID == taskID {
			removed = true
			continue
		}
		kept = append(kept, n)
	}
	l.bgNotifications = kept
	return removed
}

func (l *Loop) popBackgroundNotifications() []ai.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.bgNotifications) == 0 {
		return nil
	}
	out := make([]ai.Message, len(l.bgNotifications))
	for i, n := range l.bgNotifications {
		out[i] = n.msg
	}
	l.bgNotifications = nil
	return out
}

// Messages returns a snapshot copy of the conversation history.
func (l *Loop) Messages() []ai.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	cp := make([]ai.Message, len(l.messages))
	copy(cp, l.messages)
	return cp
}

func (l *Loop) popSteer() []ai.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.steerQ) == 0 {
		return nil
	}
	out := l.steerQ
	l.steerQ = nil
	return out
}

func (l *Loop) popFollowUp() []ai.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.followUpQ) == 0 {
		return nil
	}
	out := l.followUpQ
	l.followUpQ = nil
	return out
}

func (l *Loop) appendMessage(m ai.Message) {
	if m.Timestamp == 0 {
		m.Timestamp = time.Now().UnixMilli()
	}
	l.mu.Lock()
	l.messages = append(l.messages, m)
	if l.roundEvidence != nil && (m.Role == ai.RoleAssistant || m.Role == ai.RoleToolResult) {
		// Do not retain screenshots, thinking, or other large blocks evicted by compaction.
		evidence := ai.Message{Role: m.Role, ToolCallID: m.ToolCallID, ToolName: m.ToolName, IsError: m.IsError}
		for _, b := range m.Content {
			if b.Type == ai.BlockText || b.Type == ai.BlockToolCall {
				evidence.Content = append(evidence.Content, b)
			}
		}
		l.roundEvidence = append(l.roundEvidence, evidence)
	}
	l.mu.Unlock()
}

func (l *Loop) appendAndEmitMessage(m ai.Message) {
	if m.Timestamp == 0 {
		m.Timestamp = time.Now().UnixMilli()
	}
	l.appendMessage(m)
	cp := m
	l.emit(Event{Type: EventMessageEnd, Message: &cp})
}

// UpsertSystemSection inserts or replaces a dynamic SystemSection matched by Name.
// Callers use this to update volatile meta_context sections (such as active_goal)
// across outer rounds without mutating the cached core system prompt.
func (l *Loop) UpsertSystemSection(sec ai.SystemSection) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.cfg.SystemSections {
		if sec.Name != "" && l.cfg.SystemSections[i].Name == sec.Name {
			l.cfg.SystemSections[i] = sec
			return
		}
	}
	l.cfg.SystemSections = append(l.cfg.SystemSections, sec)
}

// IsToolReadOnly reports whether the named tool considers args read-only.
func (l *Loop) IsToolReadOnly(name string, args json.RawMessage) bool {
	return l.isCallReadOnly(ai.ContentBlock{
		Type:      ai.BlockToolCall,
		ToolName:  name,
		Arguments: args,
	})
}

func (l *Loop) emit(ev Event) {
	if l.cfg.OnEvent != nil {
		l.emitMu.Lock()
		l.cfg.OnEvent(ev)
		l.emitMu.Unlock()
	}
}

const (
	maxHookAutoContinues   = 20
	maxHookContinueDelayMs = 60000
)

// Run appends promptMsg (if non-nil) and drives the multi-turn tool & queue state machine until completion or ctx cancel.
func (l *Loop) Run(ctx context.Context, promptMsg *ai.Message) (lastAssistant *ai.Message, runErr error) {
	l.mu.Lock()
	if l.running {
		l.mu.Unlock()
		return nil, errors.New("agent: loop is already running")
	}
	l.running = true
	l.repeatFailKey = ""
	l.repeatFailCount = 0
	l.mu.Unlock()

	defer func() {
		l.mu.Lock()
		l.running = false
		l.mu.Unlock()
	}()

	if !l.cfg.SuppressAgentLifecycle {
		l.emit(Event{Type: EventAgentStart})
		defer l.emit(Event{Type: EventAgentEnd})
	}

	// Guarantee any queued Steer or FollowUp user messages are appended and persisted
	// before Run exits (and before EventAgentEnd fires), even if the provider failed or ctx canceled.
	defer func() {
		for _, sm := range l.popSteer() {
			l.appendAndEmitMessage(sm)
		}
		for _, fm := range l.popFollowUp() {
			l.appendAndEmitMessage(fm)
		}
	}()

	turnsThisRun := 0
	autoContinueCount := 0
	var lastStopReason ai.StopReason

	// Notify extension hooks that a new agent run has started (so per-run plugin counters reset).
	if ash, ok := l.cfg.Hooks.(AgentStartHook); ok && ash != nil {
		_ = ash.OnAgentStart(ctx, AgentStartEvent{SessionID: l.cfg.SessionID})
	}
	// Clear any previous run's hook_continue status badge when the user starts/continues a new run.
	l.emit(Event{
		Type:          EventUIStatusUpdated,
		UIStatusKey:   "hook_continue",
		UIStatusBadge: "",
	})

	defer func() {
		if aeh, ok := l.cfg.Hooks.(AgentEndHook); ok && aeh != nil {
			var errStr string
			if runErr != nil {
				errStr = runErr.Error()
			}
			var text string
			if lastAssistant != nil {
				text = lastAssistant.PlainText()
			}
			_ = aeh.OnAgentEnd(ctx, AgentEndEvent{
				Error:             errStr,
				Aborted:           ctx.Err() != nil,
				StopReason:        lastStopReason,
				Text:              text,
				TurnCount:         turnsThisRun,
				AutoContinueCount: autoContinueCount,
			})
		}
	}()

	if promptMsg != nil {
		l.appendAndEmitMessage(*promptMsg)
	}

	maxRetries := l.cfg.MaxRetries
	if maxRetries == 0 {
		maxRetries = 3
	} else if maxRetries < 0 {
		maxRetries = 0
	}

	for {
		if err := ctx.Err(); err != nil {
			return lastAssistant, err
		}

		// Drain any pending Steer messages before starting next LLM turn
		for _, sm := range l.popSteer() {
			l.appendAndEmitMessage(sm)
		}

		// A background delegation belongs to this run. Continue independent tool
		// work, but don't stream a provisional final answer before reports arrive.
		var childrenDone <-chan struct{}
		if source, ok := l.toolMap["subagent"].(interface {
			TakeReports() ([]ai.Message, <-chan struct{})
		}); ok {
			var reports []ai.Message
			reports, childrenDone = source.TakeReports()
			for _, report := range reports {
				l.appendAndEmitMessage(report)
			}
		}
		// Reserve the final, tool-free turn for synthesis after joining children.
		if childrenDone != nil && l.cfg.MaxTurns > 0 && turnsThisRun+1 >= l.cfg.MaxTurns {
			l.waitForReports(ctx, childrenDone)
			continue
		}
		emitStream := func(ev Event) {
			if childrenDone == nil {
				l.emit(ev)
			}
		}

		turnsThisRun++
		l.mu.Lock()
		l.turnIdx++
		turnNo := l.turnIdx
		l.mu.Unlock()

		// Resolve SystemSections (allowing optional plugin SystemPromptHook mutations)
		l.mu.Lock()
		activeSections := make([]ai.SystemSection, len(l.cfg.SystemSections))
		copy(activeSections, l.cfg.SystemSections)
		l.mu.Unlock()
		if sph, ok := l.cfg.Hooks.(SystemPromptHook); ok && sph != nil {
			if modSecs, sErr := sph.OnSystemPrompt(ctx, activeSections); sErr == nil {
				activeSections = modSecs
			}
		}

		// Pre-flight Context Compaction (Tier 1: Microcompact >=65%, Tier 2: Auto-Compact >=85%)
		if !l.cfg.DisableAutoCompact && l.cfg.ContextWindow > 0 {
			l.maybePreFlightCompact(ctx, turnNo, activeSections)
		}

		l.emit(Event{Type: EventTurnStart, TurnIdx: turnNo})

		var assistantMsg *ai.Message
		var turnUsage ai.Usage
		var streamErr error
		var stopReason ai.StopReason
		var startTS, firstTokenTS time.Time
		var req *ai.StreamRequest
		var reqBaseMsgCount int
		gotDoneEvent := false
		compactedOnOverflow := false
		imageStripStage := 0 // 0=normal(prune+sanitize), 1=strip tool images, 2=strip all images
		steeredMidStream := false
		hookContinued := false

	attemptTurn:
		for retryAttempt := 0; ; {
			l.mu.Lock()
			reqMsgs := make([]ai.Message, len(l.messages))
			copy(reqMsgs, l.messages)
			l.mu.Unlock()
			reqBaseMsgCount = len(reqMsgs)

			switch imageStripStage {
			case 0:
				reqMsgs, _ = PruneOldToolImages(reqMsgs, 3)
				reqMsgs, _ = SanitizeInvalidImages(reqMsgs)
			case 1:
				reqMsgs, _ = StripImages(reqMsgs, true, "[Tool image omitted because the provider rejected it as invalid or unsupported]")
				reqMsgs, _ = SanitizeInvalidImages(reqMsgs)
			default:
				reqMsgs, _ = StripImages(reqMsgs, false, "[Image omitted because the provider rejected it as invalid or unsupported]")
			}

			if l.cfg.Hooks != nil {
				modified, err := l.cfg.Hooks.OnContextBuild(ctx, reqMsgs)
				if err != nil {
					l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo, Error: err.Error()})
					return lastAssistant, err
				}
				reqMsgs = modified
			}

			// Inject final wrap-up notice if hitting MaxTurns ceiling (0 = unlimited)
			activeTools := l.currentToolDefs()
			if l.cfg.MaxTurns > 0 && turnsThisRun >= l.cfg.MaxTurns {
				activeTools = nil
				reqMsgs = append(reqMsgs, ai.NewUserTextMessage("[System notice: maximum turn budget reached; summarize findings now without further tool calls.]"))
			}

			req = &ai.StreamRequest{
				Model:           l.cfg.Model,
				SystemPrompt:    l.cfg.SystemPrompt,
				SystemSections:  activeSections,
				Messages:        reqMsgs,
				Tools:           activeTools,
				MaxOutputTokens: l.cfg.MaxOutputTokens,
				ThinkingEffort:  l.cfg.ThinkingEffort,
				ReasoningLevels: l.cfg.ReasoningLevels,
				ReasoningMap:    l.cfg.ReasoningMap,
				PromptCacheKey:  l.cfg.SessionID,
				SessionID:       l.cfg.SessionID,
			}

			startTS = time.Now()
			firstTokenTS = time.Time{}
			assistantMsg = nil
			turnUsage = ai.Usage{}
			streamErr = nil
			stopReason = ""
			gotDoneEvent = false
			emittedAnyDelta := false
			var partialText strings.Builder

			turnCtx, turnCancel := context.WithCancel(ctx)
			l.mu.Lock()
			l.cancelActiveTurn = turnCancel
			l.mu.Unlock()

			streamCh, err := l.cfg.Provider.Stream(turnCtx, req)
			if err != nil {
				streamErr = err
			} else {
				emitStream(Event{Type: EventMessageStart, TurnIdx: turnNo})
				idleTimeout := l.cfg.StreamIdleTimeout
				if idleTimeout == 0 {
					idleTimeout = DefaultStreamIdleTimeout
				}
				var idleTimer *time.Timer
				var idleTimerC <-chan time.Time
				if idleTimeout > 0 {
					idleTimer = time.NewTimer(idleTimeout)
					idleTimerC = idleTimer.C
				}
				lastProgress := time.Now()
			readStream:
				for {
					select {
					case sev, ok := <-streamCh:
						if !ok {
							break readStream
						}
						if sev.Type != ai.StreamEventPing {
							lastProgress = time.Now()
						}
						// Pings keep the stream alive only up to maxPingOnlyWait without real progress.
						if idleTimer != nil && (sev.Type != ai.StreamEventPing || time.Since(lastProgress) < maxPingOnlyWait) {
							if !idleTimer.Stop() {
								select {
								case <-idleTimer.C:
								default:
								}
							}
							idleTimer.Reset(idleTimeout)
						}
						if firstTokenTS.IsZero() && (sev.Type == ai.StreamEventTextDelta || sev.Type == ai.StreamEventThinkingDelta || sev.Type == ai.StreamEventToolCallStart) {
							firstTokenTS = time.Now()
						}
						switch sev.Type {
						case ai.StreamEventTextDelta:
							emittedAnyDelta = true
							partialText.WriteString(sev.TextDelta)
							emitStream(Event{Type: EventMessageUpdate, TurnIdx: turnNo, DeltaKind: "text", Delta: sev.TextDelta})
						case ai.StreamEventThinkingDelta:
							emittedAnyDelta = true
							emitStream(Event{Type: EventMessageUpdate, TurnIdx: turnNo, DeltaKind: "thinking", Delta: sev.ThinkingDelta})
						case ai.StreamEventToolCallDelta:
							emittedAnyDelta = true
							emitStream(Event{Type: EventMessageUpdate, TurnIdx: turnNo, DeltaKind: "toolcall", ToolCallID: sev.ToolCallID, ToolName: sev.ToolName, Delta: sev.ArgsDelta})
						case ai.StreamEventDone:
							gotDoneEvent = !sev.Incomplete
							assistantMsg = sev.Message
							turnUsage = sev.Usage
							stopReason = sev.StopReason
						case ai.StreamEventError:
							streamErr = sev.Err
							stopReason = ai.StopReasonError
						}
					case <-turnCtx.Done():
						streamErr = turnCtx.Err()
						break readStream
					case <-idleTimerC:
						turnCancel()
						if ctx.Err() == nil {
							stopReason = ai.StopReasonError
							streamErr = fmt.Errorf("%w: no events received for %s", ErrStreamIdleTimeout, idleTimeout)
						} else {
							streamErr = ctx.Err()
						}
						break readStream
					}
				}
				if idleTimer != nil {
					idleTimer.Stop()
				}
				// A stream that closed with neither a terminal event nor any visible output/tool call
				// (for example, only thinking deltas before dropping) must not be recorded as a silent reply.
				hasVisibleOutput := strings.TrimSpace(partialText.String()) != ""
				if streamErr == nil && assistantMsg == nil && !gotDoneEvent && !hasVisibleOutput && turnCtx.Err() == nil {
					streamErr = ai.ErrStreamEndedEmpty
					stopReason = ai.StopReasonError
				}
			}

			l.mu.Lock()
			l.cancelActiveTurn = nil
			l.mu.Unlock()
			turnCanceled := turnCtx.Err() != nil
			turnCancel()

			// If the active LLM stream was interrupted by a live Steer() call (and the parent ctx is still alive),
			// gracefully finalize the partial turn and pivot immediately to the steering message!
			if (streamErr != nil || turnCanceled) && ctx.Err() == nil && l.hasPendingSteer() {
				if partial := strings.TrimSpace(partialText.String()); partial != "" && childrenDone == nil {
					partialMsg := ai.Message{
						Role:      ai.RoleAssistant,
						Content:   []ai.ContentBlock{ai.TextBlock(partial)},
						Timestamp: time.Now().UnixMilli(),
					}
					l.appendMessage(partialMsg)
					lastAssistant = &partialMsg
					l.emit(Event{Type: EventMessageEnd, TurnIdx: turnNo, Message: &partialMsg})
				}
				l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo})
				steeredMidStream = true
				break attemptTurn
			}

			if ctx.Err() != nil && streamErr == nil {
				streamErr = ctx.Err()
			}
			if streamErr == nil && assistantMsg != nil && isThinkingOnlyWithContent(assistantMsg) && turnUsage.OutputTokens == 0 {
				// Upstream returned a terminal completion with only thinking/reasoning blocks, zero
				// visible text, zero tool calls, and zero output tokens — treat as transient empty stream.
				if strings.TrimSpace(partialText.String()) == "" && retryAttempt < maxRetries {
					streamErr = ai.ErrStreamEndedEmpty
					stopReason = ai.StopReasonError
					emittedAnyDelta = false
					gotDoneEvent = false
					assistantMsg = nil
				}
			}

			if streamErr == nil {
				if assistantMsg == nil && partialText.Len() > 0 {
					assistantMsg = &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock(partialText.String())}}
				}
				break attemptTurn
			}

			// Overflow auto-recovery: compact history once and retry immediately!
			if !compactedOnOverflow && !l.cfg.DisableAutoCompact && IsContextOverflowError(streamErr) {
				compactedOnOverflow = true
				if l.forceCompact(ctx, turnNo, "context_overflow", activeSections) {
					continue attemptTurn
				}
			}

			// Unsupported/corrupted image auto-recovery: first strip tool images (preserving
			// user attachments), then if still rejected strip all remaining images and retry.
			if !emittedAnyDelta && IsUnsupportedImageError(streamErr) {
				if imageStripStage == 0 && HasImageBlocks(req.Messages, true) {
					imageStripStage = 1
					continue attemptTurn
				}
				if imageStripStage < 2 && HasImageBlocks(req.Messages, false) {
					imageStripStage = 2
					continue attemptTurn
				}
			}

			// Transient 429/5xx/network retry with exponential backoff (only if no partial tokens were streamed yet)
			if !emittedAnyDelta && retryAttempt < maxRetries && IsRetryableProviderError(streamErr) {
				delay := RetryDelay(retryAttempt, l.cfg.RetryBaseDelay)
				retryAttempt++
				backoffCtx, backoffCancel := context.WithCancel(ctx)
				l.mu.Lock()
				l.cancelActiveTurn = backoffCancel
				l.mu.Unlock()
				sleepErr := sleepWithContext(backoffCtx, delay)
				l.mu.Lock()
				l.cancelActiveTurn = nil
				l.mu.Unlock()
				backoffCancel()
				if sleepErr != nil {
					if ctx.Err() == nil && l.hasPendingSteer() {
						l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo})
						steeredMidStream = true
						break attemptTurn
					}
					l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo, Error: sleepErr.Error()})
					return lastAssistant, sleepErr
				}
				continue attemptTurn
			}

			lastStopReason = ai.StopReasonError
			if teh, ok := l.cfg.Hooks.(TurnEndHook); ok && teh != nil {
				dec, _ := teh.OnTurnEnd(ctx, TurnEndEvent{
					TurnIdx:           turnNo,
					StopReason:        ai.StopReasonError,
					Error:             streamErr.Error(),
					IsIdleTimeout:     errors.Is(streamErr, ErrStreamIdleTimeout),
					IsRetryable:       IsRetryableProviderError(streamErr),
					Aborted:           ctx.Err() != nil,
					IncompleteStream:  !gotDoneEvent,
					Text:              partialText.String(),
					IsEmpty:           strings.TrimSpace(partialText.String()) == "",
					WillStop:          true,
					AutoContinueCount: autoContinueCount,
				})
				if dec.Continue && ctx.Err() == nil && autoContinueCount < maxHookAutoContinues && (l.cfg.MaxTurns <= 0 || turnsThisRun < l.cfg.MaxTurns) {
					if dec.DelayMs > 0 {
						delayMs := min(dec.DelayMs, maxHookContinueDelayMs)
						if sleepErr := sleepWithContext(ctx, time.Duration(delayMs)*time.Millisecond); sleepErr != nil {
							l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo, Error: sleepErr.Error()})
							return lastAssistant, sleepErr
						}
					}
					partial := strings.TrimSpace(partialText.String())
					if partial != "" && childrenDone == nil {
						partialMsg := ai.Message{
							Role:      ai.RoleAssistant,
							Content:   []ai.ContentBlock{ai.TextBlock(partial)},
							Timestamp: time.Now().UnixMilli(),
						}
						l.appendMessage(partialMsg)
						lastAssistant = &partialMsg
						l.emit(Event{Type: EventMessageEnd, TurnIdx: turnNo, Message: &partialMsg})
					}
					l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo, Error: streamErr.Error(), Reason: "hook_continue"})
					msgText := strings.TrimSpace(dec.Message)
					if msgText == "" && partial != "" {
						msgText = "Continue."
					}
					if msgText != "" {
						contMsg := ai.NewUserTextMessage(msgText)
						l.appendMessage(contMsg)
						contCopy := contMsg
						l.emit(Event{Type: EventMessageEnd, TurnIdx: turnNo, Message: &contCopy})
					}
					autoContinueCount++
					l.emit(Event{
						Type:          EventUIStatusUpdated,
						TurnIdx:       turnNo,
						UIStatusKey:   "hook_continue",
						UIStatusBadge: fmt.Sprintf("#%d", autoContinueCount),
					})
					hookContinued = true
					break attemptTurn
				}
			}

			l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo, Error: streamErr.Error()})
			return lastAssistant, streamErr
		}
		if steeredMidStream || hookContinued {
			continue
		}
		if assistantMsg == nil {
			assistantMsg = &ai.Message{Role: ai.RoleAssistant}
		}

		var toolCalls []ai.ContentBlock
		for _, b := range assistantMsg.Content {
			if b.Type == ai.BlockToolCall {
				toolCalls = append(toolCalls, b)
			}
		}
		awaitingReports := childrenDone != nil && len(toolCalls) == 0
		if !awaitingReports {
			if childrenDone != nil {
				l.emit(Event{Type: EventMessageStart, TurnIdx: turnNo})
			}
			persistedAssistant := l.sanitizeAssistantMessage(*assistantMsg)
			l.appendMessage(persistedAssistant)
			lastAssistant = &persistedAssistant
			l.emit(Event{Type: EventMessageEnd, TurnIdx: turnNo, Message: &persistedAssistant})
		}

		// Skip telemetry when the stream ended with no visible/tool output and zero token usage
		// so a heuristic fallback does not overwrite the session's real context length.
		emptyZeroUsage := isAssistantThinkingOnly(assistantMsg) && turnUsage.TotalInputTokens() == 0 && turnUsage.OutputTokens == 0
		var telemetryPtr *store.TurnTelemetry
		if !emptyZeroUsage {
			// Compute 6-category Context Windows breakdown & record telemetry
			var ttftMS int64
			if !firstTokenTS.IsZero() {
				ttftMS = firstTokenTS.Sub(startTS).Milliseconds()
			}
			durMS := time.Since(startTS).Milliseconds()

			tel := BuildTurnTelemetry(ctx, l.cfg.Store, TurnMeta{
				SessionID:     l.cfg.SessionID,
				TurnIdx:       turnNo,
				RunnerID:      l.cfg.RunnerID,
				ProviderID:    l.cfg.ProviderID,
				TriggerSource: l.cfg.TriggerSource,
				ContextWindow: l.cfg.ContextWindow,
				Pricing:       l.cfg.Pricing,
			}, req, assistantMsg, turnUsage, ttftMS, durMS)

			if l.cfg.Store != nil && l.cfg.SessionID != "" {
				_ = l.cfg.Store.RecordTurnTelemetry(ctx, tel)
			}
			if observedIn := turnUsage.TotalInputTokens(); observedIn > 0 {
				l.mu.Lock()
				l.lastObservedInputTokens = observedIn
				l.lastObservedMsgCount = reqBaseMsgCount
				l.mu.Unlock()
			}
			telemetryPtr = &tel
		}

		if awaitingReports {
			l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo, Reason: "waiting_for_subagents", Telemetry: telemetryPtr})
			l.waitForReports(ctx, childrenDone)
			continue
		}

		if len(toolCalls) > 0 {
			lastStopReason = stopReason
			if l.cfg.MaxTurns > 0 && turnsThisRun >= l.cfg.MaxTurns {
				l.skipTools(turnNo, toolCalls, "[Skipped: turn limit reached]")
				err := errors.New("agent: provider requested tools during the final summary turn")
				l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo, Telemetry: telemetryPtr, Error: err.Error()})
				return lastAssistant, err
			}
			steeredMsgs, execErr := l.executeToolBatch(ctx, turnNo, toolCalls)
			endEv := Event{Type: EventTurnEnd, TurnIdx: turnNo, Telemetry: telemetryPtr}
			if execErr != nil {
				endEv.Error = execErr.Error()
			}
			l.emit(endEv)
			if execErr != nil {
				for _, sm := range steeredMsgs {
					l.appendAndEmitMessage(sm)
				}
				return lastAssistant, execErr
			}
			if teh, ok := l.cfg.Hooks.(TurnEndHook); ok && teh != nil {
				_, _ = teh.OnTurnEnd(ctx, TurnEndEvent{
					TurnIdx:           turnNo,
					StopReason:        stopReason,
					Aborted:           ctx.Err() != nil,
					IncompleteStream:  !gotDoneEvent,
					Text:              assistantMsg.PlainText(),
					Thinking:          extractThinkingText(assistantMsg),
					ToolCallCount:     len(toolCalls),
					IsEmpty:           isAssistantEmpty(assistantMsg, len(toolCalls)),
					Usage:             turnUsage,
					WillStop:          false,
					AutoContinueCount: autoContinueCount,
				})
			}
			for _, sm := range steeredMsgs {
				l.appendMessage(sm)
				smCopy := sm
				l.emit(Event{Type: EventMessageEnd, TurnIdx: turnNo, Message: &smCopy})
			}
			// Deliver any unconsumed background task completion notices right after tool execution
			// so the model sees them in the very next turn instead of after the entire run finishes.
			for _, bm := range l.popBackgroundNotifications() {
				l.appendMessage(bm)
				bmCopy := bm
				l.emit(Event{Type: EventMessageEnd, TurnIdx: turnNo, Message: &bmCopy})
			}
			// Continue loop so model processes tool results (and any steer / background notices)
			continue
		}

		lastStopReason = stopReason
		l.emit(Event{Type: EventTurnEnd, TurnIdx: turnNo, Telemetry: telemetryPtr})

		// Check Steer queue first, then pending background notifications, then FollowUp queue before ending the run
		if steers := l.popSteer(); len(steers) > 0 {
			for _, sm := range steers {
				l.appendAndEmitMessage(sm)
			}
			continue
		}
		if bgMsgs := l.popBackgroundNotifications(); len(bgMsgs) > 0 {
			for _, bm := range bgMsgs {
				l.appendMessage(bm)
				bmCopy := bm
				l.emit(Event{Type: EventMessageEnd, Message: &bmCopy})
			}
			continue
		}
		if followUps := l.popFollowUp(); len(followUps) > 0 {
			for _, fm := range followUps {
				l.appendAndEmitMessage(fm)
			}
			continue
		}

		if teh, ok := l.cfg.Hooks.(TurnEndHook); ok && teh != nil {
			dec, _ := teh.OnTurnEnd(ctx, TurnEndEvent{
				TurnIdx:           turnNo,
				StopReason:        stopReason,
				Aborted:           ctx.Err() != nil,
				IncompleteStream:  !gotDoneEvent,
				Text:              assistantMsg.PlainText(),
				Thinking:          extractThinkingText(assistantMsg),
				ToolCallCount:     0,
				IsEmpty:           isAssistantEmpty(assistantMsg, 0),
				Usage:             turnUsage,
				WillStop:          true,
				AutoContinueCount: autoContinueCount,
			})
			if dec.Continue && ctx.Err() == nil && autoContinueCount < maxHookAutoContinues && (l.cfg.MaxTurns <= 0 || turnsThisRun < l.cfg.MaxTurns) {
				if dec.DelayMs > 0 {
					delayMs := min(dec.DelayMs, maxHookContinueDelayMs)
					if sleepErr := sleepWithContext(ctx, time.Duration(delayMs)*time.Millisecond); sleepErr != nil {
						return lastAssistant, sleepErr
					}
				}
				msgText := strings.TrimSpace(dec.Message)
				if msgText == "" {
					msgText = "Continue."
				}
				contMsg := ai.NewUserTextMessage(msgText)
				l.appendMessage(contMsg)
				contCopy := contMsg
				l.emit(Event{Type: EventMessageEnd, Message: &contCopy})
				autoContinueCount++
				l.emit(Event{
					Type:          EventUIStatusUpdated,
					TurnIdx:       turnNo,
					UIStatusKey:   "hook_continue",
					UIStatusBadge: fmt.Sprintf("#%d", autoContinueCount),
				})
				continue
			}
		}

		return lastAssistant, nil
	}
}

// A steer can interrupt the join to let the parent take another action.
func (l *Loop) waitForReports(ctx context.Context, done <-chan struct{}) {
	waitCtx, cancel := context.WithCancel(ctx)
	l.mu.Lock()
	l.cancelActiveTurn = cancel
	if len(l.steerQ) > 0 {
		cancel()
	}
	l.mu.Unlock()
	select {
	case <-done:
	case <-waitCtx.Done():
	}
	cancel()
	l.mu.Lock()
	l.cancelActiveTurn = nil
	l.mu.Unlock()
}

func (l *Loop) effectiveContextTokens(activeSections []ai.SystemSection, snapshot []ai.Message) int {
	estTokens := EstimateContextTokens(activeSections, l.cfg.SystemPrompt, l.currentToolDefs(), snapshot)

	l.mu.Lock()
	observed := l.lastObservedInputTokens
	observedCount := l.lastObservedMsgCount
	l.mu.Unlock()

	if observed <= 0 {
		return estTokens
	}
	// If messages were compacted/reset since the last observed turn, fall back to the fresh estimate.
	if len(snapshot) < observedCount {
		return estTokens
	}
	deltaTokens := 0
	if len(snapshot) > observedCount {
		deltaTokens = EstimateContextTokens(nil, "", nil, snapshot[observedCount:])
	}
	projected := observed + deltaTokens
	if projected > estTokens {
		return projected
	}
	return estTokens
}

func (l *Loop) maybePreFlightCompact(ctx context.Context, turnNo int, activeSections []ai.SystemSection) {
	if l.cfg.ContextWindow <= 0 {
		return
	}
	l.mu.Lock()
	snapshot := make([]ai.Message, len(l.messages))
	copy(snapshot, l.messages)
	l.mu.Unlock()

	estTokens := l.effectiveContextTokens(activeSections, snapshot)
	if !ShouldMicrocompact(estTokens, l.cfg.ContextWindow, l.cfg.AutoCompactThresholdPct) {
		return
	}

	// Tier 1: zero-LLM microcompaction of bulky old tool outputs, persisted as a lightweight
	// delta (pruned_tool_results) so future turns keep the pruned prefix and maintain stable
	// prompt caching without duplicating the entire message history into session_events.
	pruned, prunedMap := MicrocompactMessagesDetailed(snapshot, microcompactKeepRecent)
	if len(prunedMap) > 0 {
		beforeHeuristic := EstimateContextTokens(activeSections, l.cfg.SystemPrompt, l.currentToolDefs(), snapshot)
		afterHeuristic := EstimateContextTokens(activeSections, l.cfg.SystemPrompt, l.currentToolDefs(), pruned)
		savedTokens := max(0, beforeHeuristic-afterHeuristic)
		adjustedAfter := max(afterHeuristic, estTokens-savedTokens)

		l.mu.Lock()
		l.messages = pruned
		if l.lastObservedInputTokens > 0 {
			l.lastObservedInputTokens = max(0, l.lastObservedInputTokens-savedTokens)
		}
		l.mu.Unlock()
		snapshot = pruned
		l.emit(Event{
			Type:              EventCompaction,
			TurnIdx:           turnNo,
			Reason:            "microcompact",
			PrunedToolResults: prunedMap,
			Compaction: &CompactionInfo{
				Status:         "completed",
				Reason:         "microcompact",
				BeforeMessages: len(snapshot),
				AfterMessages:  len(snapshot),
				BeforeTokens:   estTokens,
				AfterTokens:    adjustedAfter,
			},
		})
		estTokens = adjustedAfter
	}

	// Tier 2 (per-model threshold, default 80%): full LLM-backed compaction with deterministic fallback
	if ShouldAutoCompact(estTokens, l.cfg.ContextWindow, l.cfg.AutoCompactThresholdPct) {
		l.forceCompact(ctx, turnNo, "auto_compact", activeSections)
	}
}

func (l *Loop) forceCompact(ctx context.Context, turnNo int, reason string, activeSections []ai.SystemSection) bool {
	l.mu.Lock()
	snapshot := make([]ai.Message, len(l.messages))
	copy(snapshot, l.messages)
	l.mu.Unlock()

	if len(snapshot) <= 2 {
		return false
	}

	beforeTokens := l.effectiveContextTokens(activeSections, snapshot)
	l.emit(Event{
		Type:    EventCompaction,
		TurnIdx: turnNo,
		Reason:  reason,
		Compaction: &CompactionInfo{
			Status:         "compacting",
			Reason:         reason,
			BeforeMessages: len(snapshot),
			BeforeTokens:   beforeTokens,
		},
	})

	compacted, summary, err := CompactMessages(ctx, l.cfg.Provider, l.cfg.Model, snapshot, "", l.cfg.SessionID)
	if err != nil {
		l.emit(Event{
			Type:    EventCompaction,
			TurnIdx: turnNo,
			Reason:  reason,
			Error:   err.Error(),
			Compaction: &CompactionInfo{
				Status:         "failed",
				Reason:         reason,
				BeforeMessages: len(snapshot),
				BeforeTokens:   beforeTokens,
				Error:          err.Error(),
			},
		})
		return false
	}
	if len(compacted) == 0 {
		l.emit(Event{
			Type:    EventCompaction,
			TurnIdx: turnNo,
			Reason:  reason,
			Compaction: &CompactionInfo{
				Status:         "skipped",
				Reason:         reason,
				BeforeMessages: len(snapshot),
				AfterMessages:  len(snapshot),
				BeforeTokens:   beforeTokens,
				AfterTokens:    beforeTokens,
			},
		})
		return false
	}
	// Check whether anything actually shrank (either message count or estimated token size)
	afterTokens := EstimateContextTokens(activeSections, l.cfg.SystemPrompt, l.currentToolDefs(), compacted)
	if len(compacted) >= len(snapshot) && afterTokens >= beforeTokens {
		l.emit(Event{
			Type:    EventCompaction,
			TurnIdx: turnNo,
			Reason:  reason,
			Compaction: &CompactionInfo{
				Status:         "skipped",
				Reason:         reason,
				BeforeMessages: len(snapshot),
				AfterMessages:  len(snapshot),
				BeforeTokens:   beforeTokens,
				AfterTokens:    beforeTokens,
			},
		})
		return false
	}

	l.mu.Lock()
	l.messages = compacted
	l.lastObservedInputTokens = 0
	l.lastObservedMsgCount = 0
	l.mu.Unlock()

	cp := make([]ai.Message, len(compacted))
	copy(cp, compacted)
	var summaryMsg *ai.Message
	if len(cp) > 0 {
		m := cp[0]
		summaryMsg = &m
	}
	l.emit(Event{
		Type:              EventCompaction,
		TurnIdx:           turnNo,
		Reason:            reason,
		Delta:             summary,
		Message:           summaryMsg,
		CompactedMessages: cp,
		Compaction: &CompactionInfo{
			Status:         "completed",
			Reason:         reason,
			BeforeMessages: len(snapshot),
			AfterMessages:  len(cp),
			BeforeTokens:   beforeTokens,
			AfterTokens:    afterTokens,
			Summary:        summary,
		},
	})
	return true
}

func (l *Loop) sanitizeToolArgs(toolImpl tools.Tool, raw json.RawMessage) json.RawMessage {
	if s, ok := toolImpl.(tools.ArgSanitizer); ok {
		return s.SanitizeArgs(raw)
	}
	return raw
}

func (l *Loop) sanitizeAssistantMessage(msg ai.Message) ai.Message {
	if len(msg.Content) == 0 {
		return msg
	}
	var cloned []ai.ContentBlock
	for i, b := range msg.Content {
		if b.Type != ai.BlockToolCall || len(b.Arguments) == 0 {
			continue
		}
		toolImpl, exists := l.findTool(b.ToolName)
		if !exists {
			continue
		}
		san := l.sanitizeToolArgs(toolImpl, b.Arguments)
		if string(san) == string(b.Arguments) {
			continue
		}
		if cloned == nil {
			cloned = append([]ai.ContentBlock(nil), msg.Content...)
		}
		cloned[i].Arguments = san
	}
	if cloned != nil {
		msg.Content = cloned
	}
	return msg
}

func (l *Loop) isCallReadOnly(call ai.ContentBlock) bool {
	toolImpl, exists := l.findTool(call.ToolName)
	if !exists {
		return false
	}
	args := call.Arguments
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	return toolImpl.IsReadOnly(args)
}

func (l *Loop) executeToolBatch(ctx context.Context, turnNo int, calls []ai.ContentBlock) ([]ai.Message, error) {
	var collectedSteers []ai.Message
	// Identical failing calls executed in the same batch (e.g. parallel fan-out) only
	// advance the loop breaker once; see noteToolFailure.
	countedInBatch := make(map[string]bool)

	// Bind a child context to l.cancelActiveTurn while each tool/group runs so a live Steer()
	// immediately cancels long-running tools (bash, subagent, etc.) without aborting the parent session.
	runWithSteerCancel := func(fn func(toolCtx context.Context)) {
		toolCtx, toolCancel := context.WithCancel(ctx)
		l.mu.Lock()
		alreadySteered := len(l.steerQ) > 0
		if !alreadySteered {
			l.cancelActiveTurn = toolCancel
		}
		l.mu.Unlock()
		if alreadySteered {
			toolCancel()
		}
		defer func() {
			l.mu.Lock()
			l.cancelActiveTurn = nil
			l.mu.Unlock()
			toolCancel()
		}()
		fn(toolCtx)
	}

	for i := 0; i < len(calls); {
		if err := ctx.Err(); err != nil {
			l.skipTools(turnNo, calls[i:], "[Skipped: parent cancelled]")
			return collectedSteers, err
		}
		collectedSteers = append(collectedSteers, l.popSteer()...)
		if len(collectedSteers) > 0 {
			l.skipTools(turnNo, calls[i:], "[Skipped: interrupted by user steering message]")
			break
		}

		// Read-only describes permissions. Stateful tools may still require ordering.
		end := i + 1
		if l.parallelSafe(calls[i]) {
			for end < len(calls) && end-i < 8 && l.parallelSafe(calls[end]) {
				end++
			}
		}
		group := calls[i:end]
		outcomes := make([]tools.Result, len(group))
		runWithSteerCancel(func(toolCtx context.Context) {
			var wg sync.WaitGroup
			for idx, call := range group {
				run := func() {
					outcomes[idx], _ = l.ExecuteTool(toolCtx, turnNo, call)
				}
				if len(group) == 1 {
					run()
				} else {
					wg.Go(run)
				}
			}
			wg.Wait()
		})
		// Even on abort, retain results of started calls in request order before
		// pairing the remaining calls with explicit cancellation results.
		for idx, res := range outcomes {
			call := group[idx]
			l.appendMessage(ai.NewToolResultMessage(call.ToolCallID, call.ToolName, res.Output, res.IsError, res.ExtraBlocks...))
			if res.IsError {
				// Parallel calls inside one batch that fail identically count as a single
				// failure occurrence, so the breaker measures repeated attempts across turns
				// instead of tripping on one fan-out.
				key := toolFailureKey(call)
				if countedInBatch[key] {
					continue
				}
				countedInBatch[key] = true
				if l.noteToolFailure(key) {
					// Same tool + identical arguments failed RepeatToolFailureLimit times in a row:
					// the tool is unavailable or misconfigured and the model is stuck. Abort the run
					// instead of burning tokens on an identical retry.
					reason := fmt.Sprintf("[Skipped: aborted after %s failed %d times in a row with identical arguments]", call.ToolName, RepeatToolFailureLimit)
					l.skipTools(turnNo, calls[i+idx+1:], reason)
					return collectedSteers, &RepeatToolFailureError{ToolName: call.ToolName, Count: RepeatToolFailureLimit}
				}
			} else {
				l.resetRepeatFailure()
			}
		}
		i = end
	}
	return collectedSteers, ctx.Err()
}

func (l *Loop) parallelSafe(call ai.ContentBlock) bool {
	impl, _ := l.findTool(call.ToolName)
	if policy, ok := impl.(interface{ ParallelSafe() bool }); ok && !policy.ParallelSafe() {
		return false
	}
	return l.isCallReadOnly(call)
}

// RepeatToolFailureLimit is how many times the same tool may fail in a row with
// byte-identical arguments before the loop aborts (0 disables the breaker).
const RepeatToolFailureLimit = 3

// RepeatToolFailureError is returned by Run when the loop breaker trips.
type RepeatToolFailureError struct {
	ToolName string
	Count    int
}

func (e *RepeatToolFailureError) Error() string {
	return fmt.Sprintf("agent: tool %q failed %d times in a row with identical arguments; aborting to avoid a dead loop. "+
		"The tool is unavailable or misconfigured — fix the environment (install/enable its backend) or use a different tool/approach and retry.", e.ToolName, e.Count)
}

// toolFailureKey identifies a failing tool call by tool name plus canonicalized
// arguments, so insignificant JSON differences (key order, whitespace) do not
// defeat the identical-retry check.
func toolFailureKey(call ai.ContentBlock) string {
	return call.ToolName + "\x00" + canonicalJSONArgs(call.Arguments)
}

// canonicalJSONArgs normalizes JSON arguments to a canonical encoding. It falls
// back to the trimmed raw text when the arguments are not valid JSON.
func canonicalJSONArgs(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return string(trimmed)
	}
	// JSON arrays keep their element order; object keys are sorted by encoding/json
	// so semantically identical arguments produce the same key.
	canon, err := json.Marshal(v)
	if err != nil {
		return string(trimmed)
	}
	return string(canon)
}

// noteToolFailure records a failing tool call keyed by toolFailureKey and
// reports whether the consecutive-failure threshold has been reached. Any success, or a
// failure with different arguments, resets the counter.
func (l *Loop) noteToolFailure(key string) bool {
	if RepeatToolFailureLimit <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if key == l.repeatFailKey {
		l.repeatFailCount++
	} else {
		l.repeatFailKey = key
		l.repeatFailCount = 1
	}
	return l.repeatFailCount >= RepeatToolFailureLimit
}

func (l *Loop) resetRepeatFailure() {
	l.mu.Lock()
	l.repeatFailKey = ""
	l.repeatFailCount = 0
	l.mu.Unlock()
}

func (l *Loop) skipTools(turnNo int, calls []ai.ContentBlock, reason string) {
	for _, c := range calls {
		l.appendMessage(ai.NewToolResultMessage(c.ToolCallID, c.ToolName, reason, true))
		res := tools.Result{Output: reason, IsError: true}
		l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: c.ToolCallID, ToolName: c.ToolName, ToolResult: &res})
	}
}

// ExecuteTool runs a tool through the same checks and hooks used for model
// calls. The caller owns the outer event lifecycle for non-chat invocations.
func (l *Loop) ExecuteTool(ctx context.Context, turnNo int, call ai.ContentBlock) (tools.Result, error) {
	toolImpl, exists := l.findTool(call.ToolName)
	if err := ctx.Err(); err != nil {
		res := tools.Result{Output: "[Skipped: interrupted before tool execution]", IsError: true}
		l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
		return res, err
	}
	if !exists {
		res := tools.Result{Output: fmt.Sprintf("unknown tool %q", call.ToolName), IsError: true}
		l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
		return res, nil
	}

	args := call.Arguments
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}

	// 0. Pre-execution JSON Schema Validation (catches malformed/missing arguments before hooks or approval prompts)
	if err := ValidateToolArguments(toolImpl.Definition().InputSchema, args); err != nil {
		res := tools.Result{Output: fmt.Sprintf("invalid arguments for %s: %v", call.ToolName, err), IsError: true}
		l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
		return res, nil
	}

	// 1. Plugin / Extension Pre-Tool Hook
	if l.cfg.Hooks != nil {
		// Tools that expose a hook-facing name (e.g. direct MCP adapters whose model
		// name is mcp__<ns>__<tool> but whose hook key is <ns>.<tool>) are matched
		// against that canonical name so plugin policies keep working unchanged.
		hookToolName := call.ToolName
		if named, ok := toolImpl.(interface{ HookToolName() string }); ok {
			if hn := named.HookToolName(); hn != "" {
				hookToolName = hn
			}
		}
		dec, err := l.cfg.Hooks.OnToolCall(ctx, hookToolName, args)
		if err != nil {
			res := tools.Result{Output: "hook error: " + err.Error(), IsError: true}
			l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
			return res, nil
		}
		if dec.Block {
			reason := dec.Reason
			if reason == "" {
				reason = "blocked by extension policy"
			}
			res := tools.Result{Output: "Tool execution blocked: " + reason, IsError: true}
			l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
			return res, nil
		}
		if len(dec.UpdatedArgs) > 0 {
			args = dec.UpdatedArgs
			if err := ValidateToolArguments(toolImpl.Definition().InputSchema, args); err != nil {
				res := tools.Result{Output: "invalid hook arguments: " + err.Error(), IsError: true}
				l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
				return res, nil
			}
		}
	}

	safeArgs := l.sanitizeToolArgs(toolImpl, args)

	// 2. Permission Guard Check (Online Interactive vs Headless Autonomous)
	if !toolImpl.IsReadOnly(args) {
		mode := l.PermissionMode()
		switch {
		case mode == PermissionReadOnly:
			res := tools.Result{Output: "permission denied: session is in read-only mode", IsError: true}
			l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
			return res, nil

		case mode == PermissionPlan:
			res := tools.Result{Output: "permission denied: session is in plan mode — explore with read-only tools, clarify ambiguous requirements with ask_user_question, then call exit_plan_mode with a structured plan (exact file_path:line_number references, trade-offs, verification steps) and wait for user approval before modifying files", IsError: true}
			l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
			return res, nil

		case mode.AllowsUnattendedWrites():
			// Full access and autonomous scheduled / background tasks are explicitly authorized
			// by the user to run without interactive approval prompts (still subject to
			// tool-level safety guards).
			break

		case mode == PermissionInteractive:
			if l.cfg.Approver == nil {
				res := tools.Result{Output: "permission denied: interactive approval required but no UI client connected", IsError: true}
				l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
				return res, nil
			}
			req := ApprovalRequest{
				ApprovalID: "apr_" + uuid.NewString(),
				SessionID:  l.cfg.SessionID,
				ToolCallID: call.ToolCallID,
				ToolName:   call.ToolName,
				Arguments:  safeArgs,
			}
			// Session-scoped grants: once the user allowed a folder, workspace edits,
			// bash command prefix, or tool in this session, skip repeat prompts.
			if grants := l.cfg.ApprovalGrants; grants != nil {
				if grants.AutoApproved(req) {
					break
				}
				req.ApprovalDirectory = grants.ApprovalDirectory(req)
				if sg, ok := grants.(ApprovalScopeGrants); ok {
					scope := sg.ApprovalScope(req)
					req.ApprovalScopeKind = scope.Kind
					req.ApprovalScopeValue = scope.Value
					req.ApprovalScopeLabel = scope.Label
					req.ApprovalWarning = scope.Warning
				}
			}
			decision, err := requestToolApproval(ctx, l.cfg.Approver, req, turnNo, l.emit)
			if err != nil {
				res := tools.Result{Output: "approval failed: " + err.Error(), IsError: true}
				l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
				return res, err
			}
			if !decision.Approved {
				reason := decision.Reason
				if reason == "" {
					reason = "user rejected tool execution"
				}
				res := tools.Result{Output: "Permission denied: " + reason, IsError: true}
				l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
				return res, nil
			}
			if decision.ApproveDirectory && req.ApprovalDirectory != "" && l.cfg.ApprovalGrants != nil {
				l.cfg.ApprovalGrants.RecordApproval(req)
			}
			if decision.ApproveScope && req.ApprovalScopeKind != "" && req.ApprovalScopeValue != "" {
				if sg, ok := l.cfg.ApprovalGrants.(ApprovalScopeGrants); ok {
					sg.RecordScopeApproval(req)
				}
			}

		default:
			// Fail closed: an unknown mode must never bypass the permission guard.
			res := tools.Result{Output: fmt.Sprintf("permission denied: unsupported permission mode %q", mode), IsError: true}
			l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
			return res, nil
		}
	}

	// exit_plan_mode only makes sense while the session is in plan mode; in other modes it
	// would pop a plan approval bar for a plan the user never asked for.
	if call.ToolName == "exit_plan_mode" && l.PermissionMode() != PermissionPlan {
		res := tools.Result{Output: "exit_plan_mode is only available while in plan mode. Proceed directly if the task does not require formal plan approval, or call enter_plan_mode only if a major plan needs explicit user sign-off.", IsError: true}
		l.emit(Event{Type: EventToolExecutionEnd, TurnIdx: turnNo, ToolCallID: call.ToolCallID, ToolName: call.ToolName, ToolResult: &res})
		return res, nil
	}

	l.emit(Event{
		Type:       EventToolExecutionStart,
		TurnIdx:    turnNo,
		ToolCallID: call.ToolCallID,
		ToolName:   call.ToolName,
		ToolArgs:   safeArgs,
	})

	// Capture file-level checkpoint right BEFORE write/edit modifies disk so any turn can be rewound!
	l.recordPreEditCheckpoint(ctx, turnNo, call.ToolName, call.ToolCallID, args)

	res, err := toolImpl.Execute(tools.WithToolCallID(ctx, call.ToolCallID), l.WorkDir(), args, func(delta string) {
		l.emit(Event{
			Type:       EventToolExecutionUpdate,
			TurnIdx:    turnNo,
			ToolCallID: call.ToolCallID,
			ToolName:   call.ToolName,
			Delta:      delta,
		})
	})

	// 3. Plugin / Extension Post-Tool Hook
	if err == nil && l.cfg.Hooks != nil {
		mut, hErr := l.cfg.Hooks.OnToolResult(ctx, call.ToolName, args, res)
		if hErr == nil {
			if mut.ReplaceOutput != nil {
				res.Output = *mut.ReplaceOutput
			}
			if mut.AppendText != "" {
				res.Output += mut.AppendText
			}
		}
	}

	// If the tool was canceled by a live Steer() (rather than an external error with no output),
	// normalize the emitted ToolResult so the UI renders an explicit interrupted status instead of blank output.
	if err != nil {
		res.IsError = true
		if strings.TrimSpace(res.Output) == "" {
			if l.hasPendingSteer() && errors.Is(err, context.Canceled) {
				res.Output = "[Interrupted by user steering message]"
			} else {
				res.Output = fmt.Sprintf("tool execution error: %v", err)
			}
		}
	}

	// 4. Hard Output Size Guard (prevents any single tool output from overflowing context)
	res.Output = GuardToolOutput(res.Output, DefaultMaxToolOutputBytes)

	resCopy := res
	l.emit(Event{
		Type:       EventToolExecutionEnd,
		TurnIdx:    turnNo,
		ToolCallID: call.ToolCallID,
		ToolName:   call.ToolName,
		ToolResult: &resCopy,
	})

	// Model-initiated tightening: entering plan mode switches the loop to plan for the rest
	// of the run, promotes exit_plan_mode so its schema is visible on the next turn, persists
	// the tightened mode, and notifies Server/UI. Loosening never happens here.
	if call.ToolName == "enter_plan_mode" && err == nil && !res.IsError {
		l.promoteDeferredTool("exit_plan_mode")
		if l.PermissionMode() != PermissionPlan {
			l.SetPermissionMode(PermissionPlan)
			l.persistPermissionMode(PermissionPlan)
			l.emit(Event{Type: EventPermissionModeChanged, TurnIdx: turnNo, PermissionMode: string(PermissionPlan)})
		}
	}
	return res, err
}

// persistPermissionMode writes a model-initiated mode switch (enter_plan_mode) onto the
// stored session record so the next turn and the end-of-run write-back keep it.
func (l *Loop) persistPermissionMode(mode PermissionMode) {
	if l.cfg.Store == nil || l.cfg.SessionID == "" {
		return
	}
	sess, err := l.cfg.Store.GetSession(context.Background(), l.cfg.SessionID)
	if err != nil || sess == nil || sess.PermissionMode == string(mode) {
		return
	}
	sess.PermissionMode = string(mode)
	_, _ = l.cfg.Store.CreateOrUpdateSession(context.Background(), *sess)
}

func (l *Loop) recordPreEditCheckpoint(ctx context.Context, turnNo int, toolName, toolCallID string, args json.RawMessage) {
	if l.cfg.Store == nil || l.cfg.SessionID == "" {
		return
	}
	if toolName != "write" && toolName != "edit" {
		return
	}
	var parsed struct {
		Path     string `json:"path"`
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal(args, &parsed); err != nil {
		return
	}
	target := strings.TrimSpace(parsed.Path)
	if target == "" {
		target = strings.TrimSpace(parsed.FilePath)
	}
	if target == "" {
		return
	}
	absPath := target
	curWorkDir := l.WorkDir()
	if !filepath.IsAbs(absPath) && curWorkDir != "" {
		absPath = filepath.Join(curWorkDir, absPath)
	}
	seq, err := l.cfg.Store.LatestSessionSeq(ctx, l.cfg.SessionID)
	if err != nil || seq == 0 {
		seq = uint64(max(1, turnNo))
	}
	_ = l.cfg.Store.RecordFileCheckpoint(ctx, l.cfg.SessionID, seq, toolCallID, absPath)
}

func extractThinkingText(msg *ai.Message) string {
	if msg == nil {
		return ""
	}
	var sb strings.Builder
	for _, b := range msg.Content {
		if b.Type == ai.BlockThinking && b.Thinking != "" {
			sb.WriteString(b.Thinking)
		}
	}
	return sb.String()
}

func isAssistantEmpty(msg *ai.Message, toolCallCount int) bool {
	if toolCallCount > 0 {
		return false
	}
	if msg == nil {
		return true
	}
	return strings.TrimSpace(msg.PlainText()) == ""
}

func isAssistantThinkingOnly(msg *ai.Message) bool {
	if msg == nil {
		return true
	}
	for _, b := range msg.Content {
		if b.Type == ai.BlockToolCall {
			return false
		}
		if b.Type == ai.BlockText && strings.TrimSpace(b.Text) != "" {
			return false
		}
	}
	return true
}

func isThinkingOnlyWithContent(msg *ai.Message) bool {
	if msg == nil || len(msg.Content) == 0 {
		return false
	}
	hasThinking := false
	for _, b := range msg.Content {
		switch b.Type {
		case ai.BlockToolCall:
			return false
		case ai.BlockText:
			if strings.TrimSpace(b.Text) != "" {
				return false
			}
		case ai.BlockThinking:
			hasThinking = true
		}
	}
	return hasThinking
}
