package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/remote"
	"github.com/nex-harness/nex/pkg/store"
)

func (s *Server) handleRunnerWS(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(16 * 1024 * 1024)
	defer ws.Close(websocket.StatusNormalClosure, "bye")

	ctx := r.Context()

	// Expect runner.hello as first frame
	_, rawHello, err := ws.Read(ctx)
	if err != nil {
		return
	}
	var helloEnv protocol.Envelope
	if err := json.Unmarshal(rawHello, &helloEnv); err != nil || helloEnv.Type != protocol.TypeRunnerHello {
		return
	}
	var hello protocol.RunnerHelloPayload
	if err := json.Unmarshal(helloEnv.Payload, &hello); err != nil || hello.RunnerID == "" {
		return
	}
	if !s.verifyRunnerAuthToken(ctx, hello.RunnerID, hello.AuthToken) {
		if !(strings.TrimSpace(hello.AuthToken) == "" && isDirectLocalHostRunnerRequest(r, hello.Hostname)) {
			_ = ws.Close(websocket.StatusPolicyViolation, "unauthorized runner token")
			return
		}
	}

	now := time.Now().UnixMilli()
	_ = s.store.UpsertRunner(ctx, store.RunnerRecord{
		ID:               hello.RunnerID,
		Name:             hello.Name,
		Hostname:         hello.Hostname,
		OS:               hello.OS,
		Arch:             hello.Arch,
		Shell:            hello.Shell,
		Version:          hello.Version,
		Tags:             hello.Tags,
		Status:           "online",
		LastSeenAt:       now,
		SyncedConfigRev:  hello.SyncedConfigRev,
		AuthToken:        hello.AuthToken,
		WorkspaceDefault: hello.WorkspaceDefault,
	})

	isDev := hello.IsDev || protocol.IsDevVersion(hello.Version)
	protoVer := hello.ProtocolVersion
	if protoVer <= 0 {
		protoVer = 1
	}
	meta := &runnerRuntimeMeta{
		RunnerID:        hello.RunnerID,
		OS:              hello.OS,
		Arch:            hello.Arch,
		Version:         hello.Version,
		BuildSHA:        hello.BuildSHA,
		BinarySHA256:    hello.BinarySHA256,
		ProtocolVersion: protoVer,
		Capabilities:    append([]string(nil), hello.Capabilities...),
		IsDev:           isDev,
		Elevated:        hello.Elevated,
		FullDiskAccess:  hello.FullDiskAccess,
		AppPath:         hello.AppPath,
		UpdatePhase:     hello.UpdateState,
		UpdateError:     hello.UpdateError,
		Online:          true,
		Environment:     hello.Environment,
	}
	s.evaluateRunnerUpdate(ctx, meta)
	s.setRunnerRuntimeMeta(meta)

	var reverseTargetID string
	if peerInfo, ok := remote.PeerFromContext(r.Context()); ok && peerInfo.Transport == "reverse_dial" {
		reverseTargetID = strings.TrimSpace(peerInfo.DeviceID)
	}
	rc := &runnerConn{
		id:              hello.RunnerID,
		ws:              ws,
		reverseTargetID: reverseTargetID,
		connectedAt:     time.Now(),
		ready:           make(chan struct{}),
	}
	var replacedRC *runnerConn
	s.mu.Lock()
	if prev := s.runners[hello.RunnerID]; prev != nil && prev != rc {
		prev.evicted = true
		replacedRC = prev
	}
	s.runners[hello.RunnerID] = rc
	s.mu.Unlock()
	if replacedRC != nil && replacedRC.ws != nil {
		_ = replacedRC.ws.CloseNow()
	}
	s.onRunnerConnectedTeamTasks(hello.RunnerID)

	defer func() {
		s.mu.Lock()
		evicted := rc.evicted
		stillCurrent := s.runners[hello.RunnerID] == rc
		if stillCurrent {
			delete(s.runners, hello.RunnerID)
		}
		s.mu.Unlock()
		if evicted || !stillCurrent {
			return
		}
		s.onRunnerDisconnectedTeamTasks(hello.RunnerID)
		if rec, err := s.store.GetRunner(context.Background(), hello.RunnerID); err == nil {
			rec.Status = "offline"
			rec.LastSeenAt = time.Now().UnixMilli()
			_ = s.store.UpsertRunner(context.Background(), *rec)
		}
		s.broadcastRunnerStatus(context.Background(), hello.RunnerID, "offline")
	}()

	// Send runner.welcome with latest config snapshot and update compatibility verdict.
	// The runner expects welcome as the first frame after hello, so only mark the
	// connection ready (and wake auto-connect waiters) once it has been written.
	snap, _ := s.buildConfigSnapshot(ctx, hello.RunnerID)
	autoUpdatePref, _ := s.effectiveRunnerUpdatePolicy(ctx, hello.RunnerID)
	// update_mode only selects how manual updates are delivered (runner self-update vs
	// server-side SCP deploy); when the user enabled Runner auto-update, the runner must
	// be allowed to self-update regardless of the manual delivery mode.
	autoUpdateAllowed := autoUpdatePref &&
		!meta.IsDev &&
		(meta.UpdateStatus == "update_available" || meta.UpdateStatus == "update_required") &&
		len(meta.DownloadURLs) > 0
	serverVer := strings.TrimSpace(s.cfg.Version)
	if serverVer == "" {
		serverVer = "dev"
	}
	welcomeEnv, _ := protocol.NewEnvelope(protocol.TypeRunnerWelcome, protocol.RunnerWelcomePayload{
		RunnerID:           hello.RunnerID,
		Snapshot:           snap,
		ServerVersion:      serverVer,
		MinProtocolVersion: s.effectiveMinRunnerProtocol(),
		UpdateStatus:       meta.UpdateStatus,
		UpdateReason:       meta.UpdateReason,
		TargetVersion:      meta.TargetVersion,
		TargetBuildSHA:     meta.TargetBuildSHA,
		TargetSHA256:       meta.TargetSHA256,
		DownloadURLs:       meta.DownloadURLs,
		AutoUpdateAllowed:  autoUpdateAllowed,
		Incompatible:       meta.Incompatible,
	})
	if err := rc.sendJSON(ctx, welcomeEnv); err != nil {
		return
	}
	close(rc.ready)
	s.mu.Lock()
	if s.runners[hello.RunnerID] == rc {
		s.notifyRunnerOnlineLocked(hello.RunnerID)
	}
	s.mu.Unlock()
	s.broadcastRunnerStatus(ctx, hello.RunnerID, "online")

	if hello.ActiveSessionsSynced {
		helloTime := now
		activeSet := make(map[string]bool, len(hello.ActiveSessionIDs))
		for _, id := range hello.ActiveSessionIDs {
			if id != "" {
				activeSet[id] = true
			}
		}
		go s.reconcileRunnerSessionsOnConnect(hello.RunnerID, rc, helloTime, activeSet)
	}

	// Periodic WebSocket Ping/Pong RTT measurement for this runner connection.
	pingCtx, cancelPing := context.WithCancel(ctx)
	defer cancelPing()
	go s.runRunnerLatencyProbe(pingCtx, hello.RunnerID, rc)

	for {
		msgType, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if msgType == websocket.MessageBinary {
			s.forwardBinaryFromRunner(ctx, hello.RunnerID, data)
			continue
		}

		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		env.RunnerID = hello.RunnerID

		// Resolve pending Server -> Runner RPCs (e.g. blob.fetch, workspace.req, pty.open)
		if env.ReplyTo != "" {
			s.mu.RLock()
			waitCh := s.pendingRPC[env.ReplyTo]
			s.mu.RUnlock()
			if waitCh != nil {
				select {
				case waitCh <- env:
				default:
				}
			} else if s.resolvePromptAck(env.ReplyTo, env) {
				continue
			}
			// If it was a pty.opened reply, record pty_id -> runner_id mapping
			if env.Type == protocol.TypePTYOpened {
				var p struct {
					PTYID string `json:"pty_id"`
				}
				if json.Unmarshal(env.Payload, &p) == nil && p.PTYID != "" {
					s.mu.Lock()
					s.ptyToRunner[p.PTYID] = hello.RunnerID
					s.mu.Unlock()
				}
			}
		}

		switch env.Type {
		case protocol.TypeSessionEvent:
			s.ingestRunnerSessionEvent(ctx, rc, env)

		case protocol.TypeMCPRemoteCall:
			go s.handleRunnerRemoteMCPCall(ctx, rc, env)

		case protocol.TypeACPImageGen:
			go s.handleRunnerACPImageGen(ctx, rc, env)

		case protocol.TypeMemorySync:
			go s.handleRunnerMemorySync(ctx, env)

		case protocol.TypeCronManage:
			go s.handleRunnerCronManage(ctx, rc, env)

		case protocol.TypePluginToolExec:
			go s.handleRunnerPluginToolExec(ctx, rc, env)

		case protocol.TypeTeamRunnersList:
			go s.handleTeamRunnersList(ctx, rc, env)

		case protocol.TypeTeamSyncProbe:
			go s.handleTeamSyncProbe(ctx, rc, env)

		case protocol.TypeTeamBoardOp:
			go s.handleTeamBoardOp(ctx, rc, env)

		case protocol.TypeTeamMailboxOp:
			go s.handleTeamMailboxOp(ctx, rc, env)

		case protocol.TypeTeamSpawn:
			go s.handleTeamSpawn(ctx, rc, env)

		case protocol.TypeTeamSpawnAck:
			s.handleTeamSpawnAck(ctx, rc, env)

		case protocol.TypeTeamSteer:
			s.handleTeamSteer(ctx, rc, env)

		case protocol.TypeTeamProgress:
			s.handleTeamProgress(ctx, rc, env)

		case protocol.TypeTeamResult:
			s.handleTeamResult(ctx, rc, env)

		case protocol.TypeSessionAbort:
			if strings.TrimSpace(env.SessionID) != "" {
				// Allow source runner of a cross-runner delegated task (or session owner) to abort remotely.
				allowed := false
				if sess, err := s.store.GetSession(ctx, env.SessionID); err == nil && sess != nil && sess.RunnerID == hello.RunnerID {
					allowed = true
				}
				if !allowed {
					s.mu.RLock()
					if tid := s.teamChildIndex[env.SessionID]; tid != "" {
						if route := s.teamTasks[tid]; route != nil && route.SourceRunnerID == hello.RunnerID {
							allowed = true
						}
					}
					s.mu.RUnlock()
				}
				if allowed {
					abortEnv := env
					targetOnline := false
					if sess, sErr := s.store.GetSession(ctx, abortEnv.SessionID); sErr == nil && sess != nil {
						s.mu.RLock()
						targetOnline = s.runners[sess.RunnerID] != nil
						s.mu.RUnlock()
					}
					if targetOnline {
						_ = s.abortSession(ctx, abortEnv.SessionID, abortEnv.RunnerID, &abortEnv)
					} else {
						go func() {
							bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
							defer cancel()
							_ = s.abortSession(bgCtx, abortEnv.SessionID, abortEnv.RunnerID, &abortEnv)
						}()
					}
				}
			}

		case protocol.TypeRunnerPermissionResult:
			var res protocol.RunnerPermissionResultPayload
			if json.Unmarshal(env.Payload, &res) == nil {
				s.mu.Lock()
				if cur := s.runnerMeta[hello.RunnerID]; cur != nil {
					if res.FullDiskAccess != nil {
						v := *res.FullDiskAccess
						cur.FullDiskAccess = &v
					}
					if res.AppPath != "" {
						cur.AppPath = res.AppPath
					}
				}
				s.mu.Unlock()
				s.broadcastRunnerStatus(ctx, hello.RunnerID, "online")
			}

		case protocol.TypeRunnerUpdateStatus:
			var st protocol.RunnerUpdateStatusPayload
			if json.Unmarshal(env.Payload, &st) == nil {
				s.mu.Lock()
				if cur := s.runnerMeta[hello.RunnerID]; cur != nil {
					cur.UpdatePhase = st.Phase
					cur.UpdateProgress = st.ProgressPct
					cur.UpdateMessage = st.Message
					cur.UpdateError = st.Error
					cur.UpdatePhaseUpdatedAt = time.Now()
					if st.Phase == "succeeded" {
						cur.UpdateMessage = ""
						cur.UpdateError = ""
					}
				}
				s.mu.Unlock()
				s.broadcastRunnerStatus(ctx, hello.RunnerID, "online")
				if st.Phase == "succeeded" {
					rid := hello.RunnerID
					go func() {
						timer := time.NewTimer(runnerSucceededBadgeTTL)
						defer timer.Stop()
						<-timer.C
						s.mu.Lock()
						cur := s.runnerMeta[rid]
						changed := false
						if cur != nil && cur.UpdatePhase == "succeeded" && time.Since(cur.UpdatePhaseUpdatedAt) >= runnerSucceededBadgeTTL {
							cur.UpdatePhase = ""
							cur.UpdateProgress = 0
							cur.UpdateMessage = ""
							changed = true
						}
						online := s.runners[rid] != nil
						s.mu.Unlock()
						if changed && online {
							s.broadcastRunnerStatus(context.Background(), rid, "online")
						}
					}()
				}
			}

		case protocol.TypePTYClosed:
			var closed struct {
				PTYID string `json:"pty_id"`
			}
			if json.Unmarshal(env.Payload, &closed) == nil && closed.PTYID != "" {
				s.mu.Lock()
				delete(s.ptyToRunner, closed.PTYID)
				s.mu.Unlock()
			}
			s.broadcastToAllClients(ctx, env)

		case protocol.TypeBrowserState:
			var st struct {
				Tabs []struct {
					TabID string `json:"tab_id"`
				} `json:"tabs"`
			}
			if json.Unmarshal(env.Payload, &st) == nil {
				s.mu.Lock()
				for _, tab := range st.Tabs {
					if tab.TabID != "" {
						s.browserToRunner[tab.TabID] = hello.RunnerID
					}
				}
				s.mu.Unlock()
			}
			s.broadcastToAllClients(ctx, env)

		case protocol.TypeBrowserInstall:
			// Progress broadcasts (ReplyTo == "") are forwarded live to SettingsBrowser UI.
			s.broadcastToAllClients(ctx, env)

		case protocol.TypeWorktreeEvent:
			s.handleWorktreeEventFromRunner(ctx, hello.RunnerID, env.Payload)

		case protocol.TypeSessionUpdated:
			s.handleSessionUpdatedFromRunner(ctx, hello.RunnerID, env.Payload)

		case protocol.TypeBrowserHandoff:
			s.broadcastToAllClients(ctx, env)
			var hst struct {
				SessionID string `json:"session_id"`
				TabID     string `json:"tab_id"`
				State     string `json:"state"`
				Reason    string `json:"reason,omitempty"`
				Message   string `json:"message,omitempty"`
			}
			if json.Unmarshal(env.Payload, &hst) == nil && hst.State == "awaiting_human" && hst.SessionID != "" {
				notifySessionID := hst.SessionID
				sessionTitle := ""
				if sess, err := s.store.GetSession(ctx, hst.SessionID); err == nil && sess != nil {
					sessionTitle = strings.TrimSpace(sess.Title)
					if sess.ParentSessionID != "" {
						// Escalate child browser-subagent handoffs to the parent session so the user is notified.
						notifySessionID = sess.ParentSessionID
						if parent, pErr := s.store.GetSession(ctx, sess.ParentSessionID); pErr == nil && parent != nil && strings.TrimSpace(parent.Title) != "" {
							sessionTitle = strings.TrimSpace(parent.Title)
						}
					}
				}
				s.emitClientNotification(ctx, protocol.ClientNotificationPayload{
					SessionID:    notifySessionID,
					RunnerID:     hello.RunnerID,
					Kind:         "browser_handoff",
					SessionTitle: sessionTitle,
					Title:        strings.TrimSpace(hst.Reason),
					Body:         strings.TrimSpace(hst.Message),
					RequestID:    hst.TabID,
				})
			}

		case protocol.TypeComputerState, protocol.TypeDisplayState:
			var st struct {
				StreamID string `json:"stream_id"`
			}
			if json.Unmarshal(env.Payload, &st) == nil && st.StreamID != "" {
				s.mu.Lock()
				s.computerToRunner[st.StreamID] = hello.RunnerID
				s.mu.Unlock()
			}
			s.broadcastToAllClients(ctx, env)

		case protocol.TypeDisplayWebRTCOffer, protocol.TypeDisplayWebRTCAnswer, protocol.TypeDisplayWebRTCICE:
			s.broadcastToAllClients(ctx, env)

		case protocol.TypeComputerHandoff, protocol.TypeDisplayHandoff:
			s.broadcastToAllClients(ctx, env)
			var hst struct {
				SessionID  string `json:"session_id"`
				StreamID   string `json:"stream_id"`
				TargetKind string `json:"target_kind,omitempty"`
				State      string `json:"state"`
				Reason     string `json:"reason,omitempty"`
				Message    string `json:"message,omitempty"`
			}
			if json.Unmarshal(env.Payload, &hst) == nil && hst.State == "awaiting_human" && hst.SessionID != "" {
				sessionTitle := ""
				isChild := false
				if sess, err := s.store.GetSession(ctx, hst.SessionID); err == nil && sess != nil {
					if sess.ParentSessionID != "" {
						isChild = true
					}
					sessionTitle = strings.TrimSpace(sess.Title)
				}
				if !isChild {
					kind := "computer_handoff"
					if hst.TargetKind == "browser" {
						kind = "browser_handoff"
					}
					s.emitClientNotification(ctx, protocol.ClientNotificationPayload{
						SessionID:    hst.SessionID,
						RunnerID:     hello.RunnerID,
						Kind:         kind,
						SessionTitle: sessionTitle,
						Title:        strings.TrimSpace(hst.Reason),
						Body:         strings.TrimSpace(hst.Message),
						RequestID:    hst.StreamID,
					})
				}
			}
		}
	}
}

func (s *Server) ingestRunnerSessionEvent(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var ev store.SessionEvent
	if err := json.Unmarshal(env.Payload, &ev); err != nil {
		return
	}
	if ev.SessionID == "" {
		ev.SessionID = env.SessionID
	}
	if ev.Seq == 0 {
		ev.Seq = env.Seq
	}
	if ev.SessionID == "" {
		return
	}

	// Persistence rule: transient streaming deltas (message_update / tool_execution_update)
	// are broadcast live in memory ONLY and never persisted as 1-char rows in SQLite!
	if ev.EventType == "message_update" || ev.EventType == "tool_execution_update" {
		if ev.CreatedAt == 0 {
			ev.CreatedAt = time.Now().UnixMilli()
		}
		outEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, ev)
		outEnv.SessionID = ev.SessionID
		outEnv.RunnerID = rc.id
		outEnv.Seq = ev.Seq
		s.broadcastSessionEvent(ctx, ev.SessionID, outEnv)
		return
	}

	if ev.EventType == "session_title_updated" {
		var titlePayload struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(ev.Payload, &titlePayload) == nil && strings.TrimSpace(titlePayload.Title) != "" {
			if sess, gErr := s.store.GetSession(ctx, ev.SessionID); gErr == nil && sess != nil {
				sess.Title = strings.TrimSpace(titlePayload.Title)
				_, _ = s.store.CreateOrUpdateSession(ctx, *sess)
			}
			outEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, ev)
			outEnv.SessionID = ev.SessionID
			outEnv.RunnerID = rc.id
			s.broadcastToAllClients(ctx, outEnv)
		}
		return
	}

	acknowledge := func() {
		ack, _ := protocol.NewEnvelope(protocol.TypeOutboxAck, protocol.OutboxAckPayload{
			SessionID: ev.SessionID, OutboxID: env.OutboxID, AckSeq: ev.Seq,
		})
		_ = rc.sendJSON(ctx, ack)
	}
	// Only the owning Runner may announce a plan entry or a confirmed approval.
	// Ignore invalid changes before both persistence and client replay.
	var changedMode string
	if ev.EventType == string(agent.EventPermissionModeChanged) {
		var pm agent.Event
		sess, err := s.store.GetSession(ctx, ev.SessionID)
		if err != nil || sess == nil || sess.RunnerID != rc.id || strings.HasPrefix(sess.ProviderID, "acp:") ||
			json.Unmarshal(ev.Payload, &pm) != nil || (pm.PermissionMode != string(agent.PermissionPlan) &&
			(pm.PermissionMode != string(agent.PermissionFullAccess) || pm.ApprovalID == "")) {
			acknowledge()
			return
		}
		changedMode = pm.PermissionMode
	}
	// Insert the receipt with the event before applying side effects. A lost
	// ACK must not trigger a second broadcast, metadata update or cron count.
	savedEv, err := s.store.AppendRunnerEvent(ctx, ev, rc.id, env.OutboxID)
	if err != nil {
		return
	}
	if savedEv.Seq == 0 {
		acknowledge()
		return
	}

	// Ensure session row exists on Server (including offline Cron or Subagent sessions created on Runner!)
	var evPayload struct {
		SessionMeta *store.SessionRecord `json:"session_meta,omitempty"`
		Telemetry   *store.TurnTelemetry `json:"telemetry,omitempty"`
	}
	_ = json.Unmarshal(ev.Payload, &evPayload)

	var existingSess *store.SessionRecord
	if ex, err := s.store.GetSession(ctx, ev.SessionID); err == nil && ex != nil {
		existingSess = ex
	}
	isNewCronSession := existingSess == nil && strings.HasPrefix(ev.SessionID, "sess_cron_")

	if evPayload.SessionMeta != nil {
		meta := *evPayload.SessionMeta
		if existingSess != nil {
			// Preserve Server's authoritative title (e.g. user-renamed via PATCH /api/v1/sessions/{id})
			// so Runner's stale local SessionMeta on agent_start/outbox replay never overwrites it.
			existingTitle := strings.TrimSpace(existingSess.Title)
			if existingTitle != "" && existingTitle != "Runner Session" && existingTitle != "New Conversation" {
				meta.Title = existingSess.Title
			}
			// Same for the permission mode: the Server owns it (PATCH /api/v1/sessions/{id}
			// and pushes it down), so a replayed or stale runner SessionMeta must not revert it.
			if existingMode := strings.TrimSpace(existingSess.PermissionMode); existingMode != "" {
				meta.PermissionMode = existingMode
			}
		}
		_, _ = s.store.CreateOrUpdateSession(ctx, meta)
	} else if existingSess == nil {
		_, _ = s.store.CreateOrUpdateSession(ctx, store.SessionRecord{
			ID:       ev.SessionID,
			RunnerID: rc.id,
			Title:    "Runner Session",
		})
	}

	if changedMode != "" && existingSess != nil && existingSess.PermissionMode != changedMode {
		existingSess.PermissionMode = changedMode
		_, _ = s.store.CreateOrUpdateSession(ctx, *existingSess)
	}

	if isNewCronSession {
		if jobID := parseCronSessionJobID(savedEv.SessionID); jobID != "" {
			if jobs, jErr := s.store.ListCronJobs(ctx, ""); jErr == nil {
				for _, job := range jobs {
					if job.ID == jobID {
						nowMs := time.Now().UnixMilli()
						if job.LastRunAt < nowMs {
							job.LastRunAt = nowMs
						}
						job.RunCount++
						if !job.Recurring {
							limit := job.MaxRuns
							if limit <= 0 {
								limit = 1
							}
							if job.RunCount >= limit {
								job.Enabled = false
							}
						}
						_, _ = s.store.UpsertCronJob(ctx, job)
						break
					}
				}
			}
		}
	}

	if savedEv.EventType == "agent_end" {
		if sess, gErr := s.store.GetSession(ctx, savedEv.SessionID); gErr == nil && sess != nil {
			sess.Status = "idle"
			_, _ = s.store.CreateOrUpdateSession(ctx, *sess)
		}
	}

	// Keep parent-session viewers informed about child subagent lifecycle/metadata
	// (model, thinking effort, runner, status) without polling the sessions list.
	if savedEv.EventType == "agent_start" || savedEv.EventType == "agent_end" {
		if childSess, gErr := s.store.GetSession(ctx, savedEv.SessionID); gErr == nil && childSess != nil && childSess.ParentSessionID != "" {
			s.bubbleChildSessionMeta(ctx, childSess)
		}
	}

	if evPayload.Telemetry != nil {
		tel := *evPayload.Telemetry
		tel.SessionID = ev.SessionID
		tel.RunnerID = rc.id
		_ = s.store.RecordTurnTelemetry(ctx, tel)
	}

	acknowledge()

	// Broadcast to subscribed Web/Desktop/Mobile clients
	outEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, savedEv)
	outEnv.SessionID = savedEv.SessionID
	outEnv.RunnerID = rc.id
	outEnv.Seq = savedEv.Seq
	s.broadcastSessionEvent(ctx, savedEv.SessionID, outEnv)
	if savedEv.EventType == "approval_requested" || savedEv.EventType == "ui_prompt_requested" {
		s.maybeBubbleChildInteraction(ctx, rc.id, savedEv)
	}
	s.maybeEmitSessionNotification(ctx, rc.id, savedEv)
	if savedEv.EventType == "agent_end" {
		s.maybeAutoRenameSessionAsync(savedEv.SessionID, rc.id)
	}
}

// bubbleChildSessionMeta forwards a lightweight child-session metadata snapshot to clients
// subscribed to the parent session. It is never persisted to the parent's event log.
func (s *Server) bubbleChildSessionMeta(ctx context.Context, child *store.SessionRecord) {
	if child == nil || child.ParentSessionID == "" {
		return
	}
	raw, err := json.Marshal(map[string]any{
		"type":             "subagent_session",
		"session_id":       child.ParentSessionID,
		"subagent_session": child,
	})
	if err != nil {
		return
	}
	ev := store.SessionEvent{
		SessionID: child.ParentSessionID,
		EventType: "subagent_session",
		Payload:   raw,
		CreatedAt: time.Now().UnixMilli(),
	}
	env, err := protocol.NewEnvelope(protocol.TypeSessionEvent, ev)
	if err != nil {
		return
	}
	env.SessionID = child.ParentSessionID
	env.RunnerID = child.RunnerID
	s.broadcastSessionEvent(ctx, child.ParentSessionID, env)
}

func (s *Server) maybeBubbleChildInteraction(ctx context.Context, targetRunnerID string, savedEv store.SessionEvent) {
	sess, err := s.store.GetSession(ctx, savedEv.SessionID)
	if err != nil || sess == nil || sess.ParentSessionID == "" {
		return
	}

	var parsed struct {
		ApprovalID string `json:"approval_id,omitempty"`
		ToolName   string `json:"tool_name,omitempty"`
		UIPrompt   *struct {
			RequestID string   `json:"request_id"`
			Title     string   `json:"title,omitempty"`
			Message   string   `json:"message,omitempty"`
			Options   []string `json:"options,omitempty"`
		} `json:"ui_prompt,omitempty"`
	}
	_ = json.Unmarshal(savedEv.Payload, &parsed)

	route := interactionRoute{
		ChildSessionID:  savedEv.SessionID,
		ParentSessionID: sess.ParentSessionID,
		TargetRunnerID:  targetRunnerID,
	}
	s.mu.Lock()
	if savedEv.EventType == "approval_requested" && parsed.ApprovalID != "" {
		s.approvalRoutes[parsed.ApprovalID] = route
	} else if savedEv.EventType == "ui_prompt_requested" && parsed.UIPrompt != nil && parsed.UIPrompt.RequestID != "" {
		s.uiPromptRoutes[parsed.UIPrompt.RequestID] = route
	}
	s.mu.Unlock()

	parentSess, pErr := s.store.GetSession(ctx, sess.ParentSessionID)
	if pErr != nil || parentSess == nil || parentSess.RunnerID == targetRunnerID {
		return
	}

	targetRunnerName := targetRunnerID
	if rRec, err := s.store.GetRunner(ctx, targetRunnerID); err == nil && rRec != nil && strings.TrimSpace(rRec.Name) != "" {
		targetRunnerName = rRec.Name
	}

	// Inject cross-runner metadata into the bubbled event payload for parent subscribers.
	var payloadMap map[string]any
	if json.Unmarshal(savedEv.Payload, &payloadMap) != nil || payloadMap == nil {
		return
	}
	payloadMap["child_session_id"] = savedEv.SessionID
	payloadMap["parent_session_id"] = sess.ParentSessionID
	payloadMap["target_runner_id"] = targetRunnerID
	payloadMap["target_runner_name"] = targetRunnerName
	bubbledPayload, err := json.Marshal(payloadMap)
	if err != nil {
		return
	}

	bubbledEv := savedEv
	bubbledEv.SessionID = sess.ParentSessionID
	bubbledEv.Payload = bubbledPayload
	bubbleEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, bubbledEv)
	bubbleEnv.SessionID = sess.ParentSessionID
	bubbleEnv.RunnerID = targetRunnerID
	bubbleEnv.Seq = savedEv.Seq
	s.broadcastSessionEvent(ctx, sess.ParentSessionID, bubbleEnv)

	parentTitle := strings.TrimSpace(parentSess.Title)
	if savedEv.EventType == "approval_requested" {
		s.emitClientNotification(ctx, protocol.ClientNotificationPayload{
			SessionID:    sess.ParentSessionID,
			RunnerID:     targetRunnerID,
			Kind:         "approval",
			SessionTitle: parentTitle,
			ToolName:     parsed.ToolName,
			RequestID:    parsed.ApprovalID,
		})
	} else if savedEv.EventType == "ui_prompt_requested" && parsed.UIPrompt != nil {
		body := strings.TrimSpace(parsed.UIPrompt.Message)
		if body == "" && len(parsed.UIPrompt.Options) > 0 {
			limit := len(parsed.UIPrompt.Options)
			if limit > 3 {
				limit = 3
			}
			body = strings.Join(parsed.UIPrompt.Options[:limit], " / ")
		}
		s.emitClientNotification(ctx, protocol.ClientNotificationPayload{
			SessionID:    sess.ParentSessionID,
			RunnerID:     targetRunnerID,
			Kind:         "question",
			SessionTitle: parentTitle,
			Title:        strings.TrimSpace(parsed.UIPrompt.Title),
			Body:         body,
			RequestID:    parsed.UIPrompt.RequestID,
		})
	}
}

func (s *Server) handleRunnerRemoteMCPCall(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var req protocol.MCPRemoteCallPayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		return
	}
	var respPayload protocol.MCPRemoteResultPayload
	if rec, err := s.store.GetMCPServer(ctx, req.Namespace); err == nil && rec.HostMode != "server_hosted" {
		res, rErr := s.relayMCPCallToRunner(ctx, rc.id, *rec, req)
		if rErr != nil {
			respPayload.Error = rErr.Error()
		} else {
			respPayload.Result = res
		}
	} else if s.cfg.RemoteMCP == nil {
		respPayload.Error = "no server-hosted MCP executor configured"
	} else {
		res, err := s.cfg.RemoteMCP.CallTool(ctx, req.Namespace, req.ToolName, req.Arguments)
		if err != nil {
			respPayload.Error = err.Error()
		} else {
			respPayload.Result = res
		}
	}
	replyEnv, _ := protocol.NewEnvelope(protocol.TypeMCPRemoteResult, respPayload)
	replyEnv.ReplyTo = env.ID
	_ = rc.sendJSON(ctx, replyEnv)
}

const acpImageRelayTimeout = 175 * time.Second

// handleRunnerACPImageGen relays a cross-runner ACP image generation request to an online
// Runner that has the requested ACP agent enabled.
func (s *Server) handleRunnerACPImageGen(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var req protocol.ACPImageGenPayload
	var res protocol.ACPImageGenResult
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		res.Error = "invalid acp.image.gen payload: " + err.Error()
	} else {
		out, _, err := s.dispatchACPImageGen(ctx, rc.id, "", req, acpImageRelayTimeout)
		if err != nil {
			res.Error = err.Error()
		} else {
			res = out
		}
	}
	replyEnv, _ := protocol.NewEnvelope(protocol.TypeACPImageGen, res)
	replyEnv.ReplyTo = env.ID
	_ = rc.sendJSON(ctx, replyEnv)
}

func (s *Server) dispatchACPImageGen(
	ctx context.Context,
	excludeRunnerID string,
	preferredRunnerID string,
	req protocol.ACPImageGenPayload,
	timeout time.Duration,
) (protocol.ACPImageGenResult, string, error) {
	agentID := strings.ToLower(strings.TrimSpace(req.AgentID))
	if agentID == "" {
		return protocol.ACPImageGenResult{}, "", fmt.Errorf("agent_id is required")
	}
	req.AgentID = agentID

	avail := s.acpAvailability(ctx)
	var candidates []string
	pref := strings.TrimSpace(preferredRunnerID)
	if pref != "" {
		if ids, ok := avail[pref]; ok && slices.Contains(ids, agentID) && s.runnerSupportsACP(pref) == nil {
			candidates = append(candidates, pref)
		}
	}
	var others []string
	for rid, ids := range avail {
		if rid == pref || (excludeRunnerID != "" && rid == excludeRunnerID) {
			continue
		}
		if !slices.Contains(ids, agentID) {
			continue
		}
		if s.runnerSupportsACP(rid) != nil {
			continue
		}
		others = append(others, rid)
	}
	sort.Strings(others)
	candidates = append(candidates, others...)

	if len(candidates) == 0 {
		return protocol.ACPImageGenResult{}, "", fmt.Errorf("ACP image agent %q has no online runner available", agentID)
	}

	var lastErr error
	for _, rid := range candidates {
		fwdEnv, err := protocol.NewEnvelope(protocol.TypeACPImageGen, req)
		if err != nil {
			return protocol.ACPImageGenResult{}, "", err
		}
		fwdEnv.RunnerID = rid
		reply, err := s.callRunnerRPC(ctx, rid, fwdEnv, timeout)
		if err != nil {
			lastErr = fmt.Errorf("runner %s: %w", rid, err)
			continue
		}
		var out protocol.ACPImageGenResult
		if err := json.Unmarshal(reply.Payload, &out); err != nil {
			lastErr = fmt.Errorf("runner %s: invalid response: %w", rid, err)
			continue
		}
		if out.Error != "" {
			return out, rid, fmt.Errorf("%s", out.Error)
		}
		return out, rid, nil
	}
	return protocol.ACPImageGenResult{}, "", lastErr
}

// mcpRelayCallTimeout bounds a cross-runner MCP call (runner A -> Server -> runner B); kept below the
// requesting runner's own CallRemoteMCP timeout so A always receives a structured error.
const mcpRelayCallTimeout = 110 * time.Second

// relayMCPCallToRunner forwards a runner_local MCP tool call from a runner without the MCP installed
// to an online runner that has it installed (requires ShareRemote on the MCP record).
func (s *Server) relayMCPCallToRunner(ctx context.Context, callerID string, rec store.MCPServerRecord, req protocol.MCPRemoteCallPayload) (json.RawMessage, error) {
	if !rec.ShareRemote {
		return nil, fmt.Errorf("MCP %q is not shared with other runners", rec.Name)
	}
	var candidates []string
	for _, rid := range rec.TargetRunners {
		if rid == callerID || !s.isRunnerOnline(rid) {
			continue
		}
		if meta := s.getRunnerRuntimeMetaCopy(rid); meta == nil || !hasRunnerCapability(meta.Capabilities, protocol.CapabilityMCPRelay) {
			continue
		}
		candidates = append(candidates, rid)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("MCP %q is unavailable: no online runner with it installed (installed on: %s)", rec.Name, strings.Join(rec.TargetRunners, ", "))
	}
	var lastErr error
	for _, rid := range candidates {
		env, err := protocol.NewEnvelope(protocol.TypeMCPRemoteCall, req)
		if err != nil {
			return nil, err
		}
		env.RunnerID = rid
		reply, err := s.callRunnerRPC(ctx, rid, env, mcpRelayCallTimeout)
		if err != nil {
			lastErr = fmt.Errorf("relay to runner %s: %w", rid, err)
			continue
		}
		var out protocol.MCPRemoteResultPayload
		if err := json.Unmarshal(reply.Payload, &out); err != nil {
			return nil, err
		}
		if out.Error != "" {
			return nil, fmt.Errorf("%s", out.Error)
		}
		return out.Result, nil
	}
	return nil, lastErr
}

func (s *Server) handleRunnerMemorySync(ctx context.Context, env protocol.Envelope) {
	var p protocol.MemorySyncPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return
	}
	var delta []store.MemoryRecord
	switch p.Action {
	case "upsert":
		if p.Record == nil || strings.TrimSpace(p.Record.Title) == "" || strings.TrimSpace(p.Record.Content) == "" {
			return
		}
		if strings.TrimSpace(p.SupersededID) != "" {
			saved, oldSaved, err := s.store.UpsertMemoryAndSupersede(ctx, *p.Record, p.SupersededID, "contradicted")
			if err != nil {
				return
			}
			delta = append(delta, saved)
			if oldSaved != nil {
				delta = append(delta, *oldSaved)
			}
		} else {
			saved, err := s.store.UpsertMemory(ctx, *p.Record)
			if err != nil {
				return
			}
			delta = append(delta, saved)
		}
	case "delete":
		if strings.TrimSpace(p.MemoryID) == "" {
			return
		}
		existed, err := s.store.SoftDeleteMemory(ctx, p.MemoryID, p.HardDelete)
		if err != nil || !existed {
			return
		}
		if rec, gErr := s.store.GetMemoryRaw(ctx, p.MemoryID); gErr == nil && rec != nil {
			delta = append(delta, *rec)
		}
	case "feedback":
		nowMs := time.Now().UnixMilli()
		switch p.FeedbackKind {
		case "exposure":
			_ = s.store.RecordMemoryExposures(ctx, p.MemoryIDs)
			return
		case "hit":
			if rec, reheated, err := s.store.RecordMemoryHit(ctx, p.MemoryID, nowMs); err == nil && rec != nil && reheated {
				delta = append(delta, *rec)
			} else {
				return
			}
		case "reinforce":
			if rec, err := s.store.ReinforceMemory(ctx, p.MemoryID, nowMs); err == nil && rec != nil {
				delta = append(delta, *rec)
			} else {
				return
			}
		case "anchor_stale":
			if rec, err := s.store.MarkMemoryStale(ctx, p.MemoryID, p.StaleReason); err == nil && rec != nil {
				delta = append(delta, *rec)
			} else {
				return
			}
		default:
			return
		}
	case "pull_delta":
		// Runner reconnect reconciliation: send only records newer than SinceRevision back to the requesting Runner.
		recs, err := s.store.ListMemoriesSinceRevision(ctx, p.SinceRevision)
		if err != nil || len(recs) == 0 || env.RunnerID == "" {
			return
		}
		s.mu.RLock()
		rc := s.runners[env.RunnerID]
		s.mu.RUnlock()
		if rc != nil {
			if replyEnv, eErr := protocol.NewEnvelope(protocol.TypeMemorySync, protocol.MemorySyncPayload{
				Action:  "delta",
				Records: recs,
			}); eErr == nil {
				replyEnv.RunnerID = rc.id
				_ = rc.sendJSON(ctx, replyEnv)
			}
		}
		return
	default:
		return
	}
	s.broadcastMemoryDelta(ctx, delta)
}

func (s *Server) handleClientWS(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(8 * 1024 * 1024)
	defer ws.Close(websocket.StatusNormalClosure, "bye")

	ctx := r.Context()
	cc := &clientConn{
		id:               "cli_" + uuid.NewString(),
		ws:               ws,
		subscribed:       map[string]bool{"*": true},
		ptyAttached:      make(map[string]bool),
		browserAttached:  make(map[string]bool),
		computerAttached: make(map[string]bool),
	}

	s.mu.Lock()
	s.clients[cc.id] = cc
	s.mu.Unlock()
	defer func() {
		cc.subMu.RLock()
		watchedTabs := make([]string, 0, len(cc.browserAttached))
		for tid := range cc.browserAttached {
			watchedTabs = append(watchedTabs, tid)
		}
		watchedComputers := make([]string, 0, len(cc.computerAttached))
		for sid := range cc.computerAttached {
			watchedComputers = append(watchedComputers, sid)
		}
		cc.subMu.RUnlock()

		s.mu.Lock()
		delete(s.clients, cc.id)
		var remaining []*clientConn
		for _, c := range s.clients {
			remaining = append(remaining, c)
		}
		s.mu.Unlock()

		// Stop runner screencasts when no remaining viewer watches those tabs.
		for _, tid := range watchedTabs {
			stillWatched := false
			for _, other := range remaining {
				other.subMu.RLock()
				if other.browserAttached[tid] {
					stillWatched = true
				}
				other.subMu.RUnlock()
				if stillWatched {
					break
				}
			}
			if !stillWatched {
				s.mu.RLock()
				rid := s.browserToRunner[tid]
				rc := s.runners[rid]
				s.mu.RUnlock()
				if rc != nil {
					stopEnv, _ := protocol.NewEnvelope(protocol.TypeBrowserControl, map[string]any{
						"action": "stream_stop",
						"tab_id": tid,
					})
					_ = rc.sendJSON(context.Background(), stopEnv)
				}
			}
		}

		for _, sid := range watchedComputers {
			stillWatched := false
			for _, other := range remaining {
				other.subMu.RLock()
				if other.computerAttached[sid] {
					stillWatched = true
				}
				other.subMu.RUnlock()
				if stillWatched {
					break
				}
			}
			if !stillWatched {
				s.mu.RLock()
				rid := s.computerToRunner[sid]
				rc := s.runners[rid]
				s.mu.RUnlock()
				if rc != nil {
					stopEnv, _ := protocol.NewEnvelope(protocol.TypeDisplaySessionStop, map[string]any{
						"stream_id": sid,
					})
					_ = rc.sendJSON(context.Background(), stopEnv)
					legacyStop, _ := protocol.NewEnvelope(protocol.TypeComputerControl, map[string]any{
						"action":    "stream_stop",
						"stream_id": sid,
					})
					_ = rc.sendJSON(context.Background(), legacyStop)
				}
			}
		}
	}()

	for {
		msgType, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if msgType == websocket.MessageBinary {
			s.forwardBinaryFromClient(ctx, cc, data)
			continue
		}

		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}

		if env.Type == protocol.TypeSessionPrompt || env.Type == protocol.TypeSessionSteer {
			var cfg struct {
				protocol.SessionConfigPayload
				ProviderID string `json:"provider_id"`
				ACPMode    string `json:"acp_mode"`
			}
			err := json.Unmarshal(env.Payload, &cfg)
			if env.Type == protocol.TypeSessionSteer && cfg.PermissionMode != "" {
				if sess, err := s.store.GetSession(ctx, env.SessionID); err == nil && sess != nil {
					cfg.ProviderID = sess.ProviderID
				}
			}
			if err != nil || (cfg.PermissionMode != "" && !validSessionMode(cfg.ProviderID, cfg.PermissionMode)) ||
				(cfg.ACPMode != "" && !validACPModeToken(cfg.ACPMode)) ||
				(cfg.SessionID != "" && env.SessionID != "" && cfg.SessionID != env.SessionID) {
				reply, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": "invalid session or permission_mode"})
				reply.ReplyTo, reply.SessionID = env.ID, env.SessionID
				_ = cc.sendJSON(ctx, reply)
				continue
			}
		}

		switch env.Type {
		case protocol.TypeClientSubscribe:
			var sub protocol.ClientSubscribePayload
			if json.Unmarshal(env.Payload, &sub) == nil && sub.SessionID != "" {
				cc.subMu.Lock()
				cc.subscribed[sub.SessionID] = true
				cc.subMu.Unlock()

				// Replay missed events > last_seen_seq immediately!
				if missed, err := s.store.ListSessionEventsAfter(ctx, sub.SessionID, sub.LastSeenSeq); err == nil {
					stripClientUnusedEventPayloads(missed)
					for _, mev := range missed {
						replayEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, mev)
						replayEnv.SessionID = mev.SessionID
						replayEnv.Seq = mev.Seq
						_ = cc.sendJSON(ctx, replayEnv)
					}
				}
			}

		case protocol.TypeClientUnsubscribe:
			var unsub protocol.ClientUnsubscribePayload
			if json.Unmarshal(env.Payload, &unsub) == nil && unsub.SessionID != "" {
				cc.subMu.Lock()
				delete(cc.subscribed, unsub.SessionID)
				cc.subMu.Unlock()
			}

		case protocol.TypeClientPing:
			pong, _ := protocol.NewEnvelope(protocol.TypeClientPong, map[string]any{})
			pong.ReplyTo = env.ID
			_ = cc.sendJSON(ctx, pong)

		case protocol.TypeSessionPrompt:
			s.routeClientPrompt(ctx, cc, env)

		case protocol.TypeSessionAbort:
			s.handleClientAbort(ctx, cc, env)

		case protocol.TypeSessionConfig:
			// Session configuration is pushed by the Server after a validated PATCH.
			reply, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": "use PATCH to update session settings"})
			reply.ReplyTo, reply.SessionID = env.ID, env.SessionID
			_ = cc.sendJSON(ctx, reply)

		case protocol.TypeSessionSteer, protocol.TypeSessionFollowUp, protocol.TypeSessionBgTaskStop,
			protocol.TypeApprovalResolve, protocol.TypeUIResolve, protocol.TypeBrowserInput, protocol.TypeBrowserHandoff,
			protocol.TypeComputerInput, protocol.TypeComputerHandoff,
			protocol.TypeDisplayInput, protocol.TypeDisplayHandoff, protocol.TypeDisplayWebRTCICE:
			s.forwardControlToRunner(ctx, cc, env)

		case protocol.TypeWorkspaceReq, protocol.TypeWorktreeReq, protocol.TypePTYOpen, protocol.TypePTYResize, protocol.TypePTYClose, protocol.TypePTYList,
			protocol.TypeBrowserControl, protocol.TypeBrowserProbe, protocol.TypeBrowserClearData,
			protocol.TypeComputerControl, protocol.TypeComputerProbe,
			protocol.TypeDisplayProbe, protocol.TypeDisplaySessionStart, protocol.TypeDisplaySessionUpdate, protocol.TypeDisplaySessionStop,
			protocol.TypeDisplayWebRTCOffer, protocol.TypeDisplayWebRTCAnswer:
			go s.proxyClientRPC(ctx, cc, env)

		case protocol.TypeDisplayInstall:
			go s.proxyClientRPCWithTimeout(ctx, cc, env, 10*time.Minute)

		case protocol.TypeBrowserInstall:
			go s.proxyClientRPCWithTimeout(ctx, cc, env, 5*time.Minute)
		}
	}
}

func (s *Server) routeClientPrompt(ctx context.Context, cc *clientConn, env protocol.Envelope) {
	var p protocol.PromptPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return
	}
	if p.RunnerID == "" {
		p.RunnerID = env.RunnerID
	}
	_, _ = s.dispatchPromptInternal(ctx, cc, env.ID, p)
}

func (s *Server) dispatchPromptInternal(ctx context.Context, cc *clientConn, envID string, p protocol.PromptPayload) (string, error) {
	if p.SessionID == "" {
		p.SessionID = "sess_" + uuid.NewString()
	}
	// Client retries after a reconnect reuse prompt_id; accept each prompt once.
	if s.promptAlreadyAccepted(p.SessionID, p.PromptID) {
		return p.SessionID, nil
	}
	title := p.Text
	if runes := []rune(title); len(runes) > 48 {
		title = string(runes[:48]) + "..."
	}
	if title == "" {
		title = "New Conversation"
	}

	effortToSave := strings.TrimSpace(string(p.ThinkingEffort))
	if effortToSave == "" {
		effortToSave = "off"
	}
	if existing, err := s.store.GetSession(ctx, p.SessionID); err != nil {
		wtID := strings.TrimSpace(p.WorktreeID)
		projPath := strings.TrimSpace(p.ProjectPath)
		if wtID == "" && p.RunnerID != "" && strings.TrimSpace(p.WorkspacePath) != "" {
			if matchedWT, wErr := s.store.GetWorktreeByPath(ctx, p.RunnerID, strings.TrimSpace(p.WorkspacePath)); wErr == nil && matchedWT != nil {
				wtID = matchedWT.ID
				if projPath == "" {
					projPath = matchedWT.RepoRootPath
				}
			}
		} else if wtID != "" && projPath == "" {
			if wtRec, wErr := s.store.GetWorktree(ctx, wtID); wErr == nil && wtRec != nil {
				projPath = wtRec.RepoRootPath
				if p.WorkspacePath == "" {
					p.WorkspacePath = wtRec.WorktreePath
				}
			}
		}
		if wtID != "" {
			s.store.TouchWorktreeUsed(ctx, wtID)
		}
		_, _ = s.store.CreateOrUpdateSession(ctx, store.SessionRecord{
			ID:               p.SessionID,
			RunnerID:         p.RunnerID,
			Title:            title,
			WorkspacePath:    p.WorkspacePath,
			WorktreeID:       wtID,
			ProjectPath:      projPath,
			AgentProfileSlug: p.AgentProfileSlug,
			ProviderID:       p.ProviderID,
			ModelID:          p.ModelID,
			ThinkingEffort:   effortToSave,
			PermissionMode:   p.PermissionMode,
			AcpMode:          p.ACPMode,
			Status:           "running",
		})
	} else {
		p.RunnerID = existing.RunnerID
		if p.WorkspacePath == "" {
			p.WorkspacePath = existing.WorkspacePath
		}
		if existing.WorktreeID != "" {
			p.WorktreeID = existing.WorktreeID
			s.store.TouchWorktreeUsed(ctx, existing.WorktreeID)
		}
		if existing.ProjectPath != "" && p.ProjectPath == "" {
			p.ProjectPath = existing.ProjectPath
		}
		if existing.AgentProfileSlug != "" && p.AgentProfileSlug == "" {
			p.AgentProfileSlug = existing.AgentProfileSlug
		}
		if existing.SourcePluginID != "" && p.SourcePluginID == "" {
			p.SourcePluginID = existing.SourcePluginID
		}
		if existing.ExternalKey != "" && p.ExternalKey == "" {
			p.ExternalKey = existing.ExternalKey
		}
		if p.ProviderID != "" {
			existing.ProviderID = p.ProviderID
		}
		if p.ModelID != "" {
			existing.ModelID = p.ModelID
		}
		if p.PermissionMode != "" {
			existing.PermissionMode = p.PermissionMode
		}
		if p.ACPMode != "" {
			existing.AcpMode = p.ACPMode
		} else if existing.AcpMode != "" {
			p.ACPMode = existing.AcpMode
		}
		existing.ThinkingEffort = effortToSave
		existing.Status = "running"
		existing.UpdatedAt = time.Now().UnixMilli()
		existing.LastActiveAt = existing.UpdatedAt
		_, _ = s.store.CreateOrUpdateSession(ctx, *existing)
	}

	if cc != nil {
		cc.subMu.Lock()
		cc.subscribed[p.SessionID] = true
		cc.subMu.Unlock()
	}

	failPromptDispatch := func(dctx context.Context, errMsg string) {
		s.persistUserMessageEvent(dctx, p.SessionID, p.RunnerID, p.Text, p.Images)
		// The Runner never executed this prompt, so its local history lacks the user
		// message persisted above; resync the authoritative Server history next time.
		s.markHistorySyncNeeded(p.SessionID)

		if sess, gErr := s.store.GetSession(dctx, p.SessionID); gErr == nil && sess != nil {
			sess.Status = "idle"
			_, _ = s.store.CreateOrUpdateSession(dctx, *sess)
		}
		raw, _ := json.Marshal(map[string]any{
			"type":   "agent_end",
			"reason": "error",
			"error":  errMsg,
		})
		if savedEv, sErr := s.store.AppendSessionEvent(dctx, store.SessionEvent{
			SessionID: p.SessionID,
			TurnIdx:   0,
			EventType: "agent_end",
			Payload:   raw,
		}, false); sErr == nil {
			outEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, savedEv)
			outEnv.SessionID = savedEv.SessionID
			outEnv.RunnerID = p.RunnerID
			outEnv.Seq = savedEv.Seq
			s.broadcastSessionEvent(dctx, savedEv.SessionID, outEnv)
		}

		if cc != nil {
			errEnv, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{
				"error": errMsg,
			})
			errEnv.ReplyTo = envID
			errEnv.SessionID = p.SessionID
			_ = cc.sendJSON(dctx, errEnv)
		}
	}

	dispatch := func(dctx context.Context, rc *runnerConn) {
		if err := rc.waitReady(dctx); err != nil {
			failPromptDispatch(dctx, "runner connection not ready: "+err.Error())
			return
		}
		if err := s.checkRunnerCompatible(dctx, p.RunnerID); err != nil {
			failPromptDispatch(dctx, err.Error())
			return
		}
		if syncErr := s.ensureSessionHistorySynced(dctx, p.RunnerID, p.SessionID); syncErr != nil {
			s.markHistorySyncNeeded(p.SessionID)
			failPromptDispatch(dctx, "failed to sync session history to runner: "+syncErr.Error())
			return
		}
		promptEnvID := envID
		if promptEnvID == "" {
			promptEnvID = "prompt_" + uuid.NewString()
		}
		dispatchPayload := p
		var consumedPendingID int64
		dispatchPayload.Text, consumedPendingID = s.prependPendingExternalContext(dctx, p.SessionID, p.Text)
		preSeq := s.sessionLatestEventSeq(dctx, p.SessionID)
		fwdEnv, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, dispatchPayload)
		fwdEnv.ID = promptEnvID
		fwdEnv.SessionID = p.SessionID
		fwdEnv.RunnerID = p.RunnerID
		waiter := &promptAckWaiter{done: make(chan struct{})}
		s.mu.Lock()
		if s.promptAcks == nil {
			s.promptAcks = make(map[string]*promptAckWaiter)
		}
		s.promptAcks[promptEnvID] = waiter
		s.mu.Unlock()
		if sendErr := rc.sendJSON(dctx, fwdEnv); sendErr != nil {
			s.dropPromptAck(promptEnvID)
			failPromptDispatch(dctx, "failed to deliver prompt to runner: "+sendErr.Error())
			return
		}
		if consumedPendingID > 0 {
			_ = s.store.MarkPendingContextConsumed(dctx, p.SessionID, consumedPendingID)
		}
		go s.awaitPromptDelivery(p.SessionID, p.RunnerID, rc, promptEnvID, preSeq, waiter, failPromptDispatch)
	}

	s.mu.RLock()
	rc := s.runners[p.RunnerID]
	s.mu.RUnlock()
	if rc != nil {
		dispatch(ctx, rc)
		return p.SessionID, nil
	}

	// Runner is offline: register a cancelable pending prompt so a client abort can suppress
	// dispatch, wake the Server -> Runner active-dial worker, and wait up to the configured
	// timeout for the runner to complete its WebSocket hello registration.
	pp := s.registerPendingPrompt(p.SessionID, p.RunnerID, p.Text, p.Images)
	go func() {
		defer s.finishPendingPrompt(p.SessionID, pp)
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		connectCtx, connectCancel := context.WithTimeout(bgCtx, s.effectiveRunnerConnectTimeout())
		defer connectCancel()
		waitCtx, waitCancel := context.WithCancel(connectCtx)
		defer waitCancel()
		go func() {
			select {
			case <-pp.cancel:
				waitCancel()
			case <-waitCtx.Done():
			}
		}()

		if err := s.ensureRunnerOnline(waitCtx, p.RunnerID); err != nil {
			if pp.isCanceled() {
				return
			}
			failPromptDispatch(bgCtx, err.Error())
			return
		}
		if !s.takePendingPromptForDispatch(p.SessionID, pp) {
			return
		}
		s.mu.RLock()
		rc := s.runners[p.RunnerID]
		s.mu.RUnlock()
		if rc == nil {
			failPromptDispatch(bgCtx, "target runner is offline: "+p.RunnerID)
			return
		}
		dispatch(bgCtx, rc)
	}()
	return p.SessionID, nil
}

func (s *Server) sessionLatestEventSeq(ctx context.Context, sessionID string) uint64 {
	evs, _, err := s.store.ListSessionEventsPage(ctx, sessionID, 0, 1)
	if err != nil || len(evs) == 0 {
		return 0
	}
	return evs[len(evs)-1].Seq
}

const maxForkSyncChunkBytes = 4 * 1024 * 1024

func chunkSessionEvents(evs []store.SessionEvent, maxBytes int) [][]store.SessionEvent {
	if len(evs) == 0 {
		return [][]store.SessionEvent{nil}
	}
	if maxBytes <= 0 {
		maxBytes = maxForkSyncChunkBytes
	}
	var chunks [][]store.SessionEvent
	var cur []store.SessionEvent
	curBytes := 0
	for _, ev := range evs {
		// Conservative byte estimate: payload + metadata overhead.
		est := len(ev.Payload) + 256
		for _, h := range ev.BlobHashes {
			est += len(h) + 4
		}
		if len(cur) > 0 && curBytes+est > maxBytes {
			chunks = append(chunks, cur)
			cur = nil
			curBytes = 0
		}
		cur = append(cur, ev)
		curBytes += est
	}
	if len(cur) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

// triggerAsyncHistorySync marks sessionID for sync and proactively mirrors it in the background
// if the target Runner is online, so HTTP /fork and /truncate return immediately.
func (s *Server) triggerAsyncHistorySync(runnerID, sessionID string) {
	if strings.TrimSpace(runnerID) == "" || strings.TrimSpace(sessionID) == "" {
		return
	}
	s.markHistorySyncNeeded(sessionID)
	s.mu.RLock()
	online := s.runners[runnerID] != nil
	s.mu.RUnlock()
	if !online {
		return
	}
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.ensureSessionHistorySynced(bgCtx, runnerID, sessionID)
	}()
}

// ensureSessionHistorySynced joins any in-flight history sync or performs one if
// sessionID has pending unsynced state (in-memory flag or persisted fork metadata).
func (s *Server) ensureSessionHistorySynced(ctx context.Context, runnerID, sessionID string) error {
	return s.doSessionHistorySync(ctx, runnerID, sessionID, true)
}

// syncSessionHistoryToRunner unconditionally pushes the Server's authoritative event log
// to a Runner (chunked safely below the WebSocket frame limit), coalescing concurrent syncs.
func (s *Server) syncSessionHistoryToRunner(ctx context.Context, runnerID, sessionID string) error {
	return s.doSessionHistorySync(ctx, runnerID, sessionID, false)
}

func (s *Server) doSessionHistorySync(ctx context.Context, runnerID, sessionID string, onlyIfNeeded bool) error {
	if strings.TrimSpace(runnerID) == "" || strings.TrimSpace(sessionID) == "" {
		return nil
	}

	s.mu.Lock()
	if s.inFlightHistorySync == nil {
		s.inFlightHistorySync = make(map[string]*historySyncCall)
	}
	if existing := s.inFlightHistorySync[sessionID]; existing != nil {
		s.mu.Unlock()
		select {
		case <-existing.done:
			if existing.err == nil {
				return nil
			}
			// If the in-flight call failed and caller needs sync, fall through to retry once.
			if !onlyIfNeeded {
				return existing.err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
		if existing2 := s.inFlightHistorySync[sessionID]; existing2 != nil {
			s.mu.Unlock()
			select {
			case <-existing2.done:
				return existing2.err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	pendingFlag := s.pendingHistorySync[sessionID]
	if onlyIfNeeded && !pendingFlag {
		s.mu.Unlock()
		if _, hasMeta := s.loadSessionForkMeta(ctx, sessionID); !hasMeta {
			return nil
		}
		s.mu.Lock()
		if existing := s.inFlightHistorySync[sessionID]; existing != nil {
			s.mu.Unlock()
			select {
			case <-existing.done:
				return existing.err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	call := &historySyncCall{done: make(chan struct{})}
	s.inFlightHistorySync[sessionID] = call
	s.mu.Unlock()

	var syncErr error
	defer func() {
		call.err = syncErr
		s.mu.Lock()
		if syncErr == nil {
			delete(s.pendingHistorySync, sessionID)
		}
		if s.inFlightHistorySync[sessionID] == call {
			delete(s.inFlightHistorySync, sessionID)
		}
		s.mu.Unlock()
		close(call.done)
	}()

	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil || sess == nil {
		syncErr = fmt.Errorf("session %s not found", sessionID)
		return syncErr
	}
	evs, err := s.store.ListSessionEventsAfter(ctx, sessionID, 0)
	if err != nil {
		syncErr = err
		return syncErr
	}
	forkMeta, hasForkMeta := s.loadSessionForkMeta(ctx, sessionID)
	chunks := chunkSessionEvents(evs, maxForkSyncChunkBytes)
	total := len(chunks)

	for i, chunk := range chunks {
		payload := protocol.SessionForkSyncPayload{
			Session:    *sess,
			Events:     chunk,
			ChunkIndex: i,
			ChunkTotal: total,
		}
		if hasForkMeta && i == total-1 {
			payload.SourceSessionID = forkMeta.SourceSessionID
			payload.ForkAtTip = forkMeta.ForkAtTip
		}
		env, err := protocol.NewEnvelope(protocol.TypeSessionForkSync, payload)
		if err != nil {
			syncErr = err
			return syncErr
		}
		env.RunnerID = runnerID
		env.SessionID = sessionID
		reply, err := s.callRunnerRPC(ctx, runnerID, env, 10*time.Second)
		if err != nil {
			syncErr = err
			return syncErr
		}
		if reply.Type == protocol.TypeError {
			var errBody struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(reply.Payload, &errBody)
			if strings.TrimSpace(errBody.Error) != "" {
				syncErr = fmt.Errorf("%s", errBody.Error)
			} else {
				syncErr = fmt.Errorf("runner rejected session history sync")
			}
			return syncErr
		}
	}

	if hasForkMeta {
		s.clearSessionForkMeta(ctx, sessionID)
	}
	return nil
}

// awaitPromptDelivery confirms the Runner received the prompt. A Runner that does not
// acknowledge in time (half-open connection, sleeping host) is evicted and the prompt is
// failed explicitly (persisting the user message) instead of vanishing silently.
func (s *Server) awaitPromptDelivery(
	sessionID, runnerID string,
	rc *runnerConn,
	promptEnvID string,
	preSeq uint64,
	waiter *promptAckWaiter,
	fail func(context.Context, string),
) {
	timer := time.NewTimer(s.effectivePromptAckTimeout())
	defer timer.Stop()
	select {
	case <-waiter.done:
		if waiter.err != "" {
			bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			fail(bgCtx, waiter.err)
		}
		return
	case <-timer.C:
	}
	if !s.dropPromptAck(promptEnvID) {
		<-waiter.done
		if waiter.err != "" {
			bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			fail(bgCtx, waiter.err)
		}
		return
	}
	// A lost ack on a live Runner is harmless when the session already produced events.
	if s.sessionLatestEventSeq(context.Background(), sessionID) > preSeq {
		return
	}
	s.mu.Lock()
	current := s.runners[runnerID] == rc
	s.mu.Unlock()
	if current && rc.ws != nil {
		_ = rc.ws.CloseNow()
	}
	bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fail(bgCtx, "runner did not acknowledge prompt")
}

func (s *Server) finalizeSessionInterrupted(ctx context.Context, sessionID, runnerID, reason string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil || sess == nil || sess.Status != "running" {
		return false
	}
	if runnerID == "" {
		runnerID = sess.RunnerID
	}
	sess.Status = "idle"
	if _, err := s.store.CreateOrUpdateSession(ctx, *sess); err != nil {
		return false
	}
	if sess.ParentSessionID != "" {
		s.bubbleChildSessionMeta(ctx, sess)
	}

	// Finalize running child sessions before broadcasting parent's agent_end so
	// clients reacting to parent completion observe consistent idle state across the tree.
	if children, cErr := s.store.ListSessions(ctx, runnerID, true); cErr == nil {
		for _, child := range children {
			if child.ParentSessionID == sessionID && child.Status == "running" {
				s.finalizeSessionInterrupted(ctx, child.ID, runnerID, reason)
			}
		}
	}

	payload, _ := json.Marshal(map[string]any{
		"type":   "agent_end",
		"reason": reason,
	})
	savedEv, err := s.store.AppendSessionEvent(ctx, store.SessionEvent{
		SessionID: sessionID,
		TurnIdx:   0,
		EventType: "agent_end",
		Payload:   payload,
	}, false)
	if err == nil {
		outEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, savedEv)
		outEnv.SessionID = savedEv.SessionID
		outEnv.RunnerID = runnerID
		outEnv.Seq = savedEv.Seq
		s.broadcastSessionEvent(ctx, savedEv.SessionID, outEnv)
	}
	return true
}

func (s *Server) reconcileRunnerSessionsOnConnect(runnerID string, rc *runnerConn, helloTime int64, activeSet map[string]bool) {
	delay := s.effectiveReconcileDelay()
	if delay > 0 {
		time.Sleep(delay)
	}
	s.mu.RLock()
	cur := s.runners[runnerID]
	s.mu.RUnlock()
	if cur != rc {
		return
	}
	bgCtx := context.Background()
	sessions, err := s.store.ListSessions(bgCtx, runnerID, true)
	if err != nil {
		return
	}
	for _, sess := range sessions {
		if sess.Status != "running" {
			continue
		}
		if activeSet[sess.ID] {
			continue
		}
		if sess.LastActiveAt > helloTime {
			continue
		}
		s.finalizeSessionInterrupted(bgCtx, sess.ID, runnerID, "runner_restarted")
	}
}

func (s *Server) abortSession(ctx context.Context, sessionID, hintRunnerID string, rawEnv *protocol.Envelope) bool {
	return s.abortSessionVisited(ctx, sessionID, hintRunnerID, rawEnv, map[string]bool{})
}

func (s *Server) abortSessionVisited(ctx context.Context, sessionID, hintRunnerID string, rawEnv *protocol.Envelope, visited map[string]bool) bool {
	if strings.TrimSpace(sessionID) == "" || visited[sessionID] {
		return false
	}
	visited[sessionID] = true

	// A prompt still waiting for its offline runner to auto-connect must never be
	// dispatched after the user pressed Stop.
	if pp := s.cancelPendingPrompt(sessionID); pp != nil {
		s.finalizeCanceledPendingPrompt(ctx, sessionID, pp)
		return true
	}

	runnerID := hintRunnerID
	if sess, err := s.store.GetSession(ctx, sessionID); err == nil && sess != nil && sess.RunnerID != "" {
		runnerID = sess.RunnerID
	}

	// Collect active cross-runner child sessions (from store and active teamTasks) before forwarding abort.
	type childTarget struct {
		sessionID string
		runnerID  string
	}
	var remoteChildren []childTarget
	seenChild := map[string]bool{}
	if children, err := s.store.ListChildSessions(ctx, sessionID); err == nil {
		for _, ch := range children {
			if ch.ID == "" || ch.ID == sessionID || seenChild[ch.ID] {
				continue
			}
			if ch.Status == "running" && ch.RunnerID != "" && ch.RunnerID != runnerID {
				seenChild[ch.ID] = true
				remoteChildren = append(remoteChildren, childTarget{sessionID: ch.ID, runnerID: ch.RunnerID})
			}
		}
	}
	s.mu.RLock()
	for _, route := range s.teamTasks {
		if route.ParentSessionID == sessionID && route.ChildSessionID != "" && !seenChild[route.ChildSessionID] {
			if route.TargetRunnerID != "" && route.TargetRunnerID != runnerID {
				seenChild[route.ChildSessionID] = true
				remoteChildren = append(remoteChildren, childTarget{sessionID: route.ChildSessionID, runnerID: route.TargetRunnerID})
			}
		}
	}
	rc := s.runners[runnerID]
	s.mu.RUnlock()

	for _, ch := range remoteChildren {
		s.abortSessionVisited(ctx, ch.sessionID, ch.runnerID, nil, visited)
	}

	if rc == nil {
		if err := s.ensureRunnerOnline(ctx, runnerID); err == nil {
			s.mu.RLock()
			rc = s.runners[runnerID]
			s.mu.RUnlock()
		}
		if rc == nil {
			return s.finalizeSessionInterrupted(ctx, sessionID, runnerID, "aborted_offline")
		}
	}

	var lastSeqBefore uint64
	if evs, err := s.store.ListSessionEventsAfter(ctx, sessionID, 0); err == nil && len(evs) > 0 {
		lastSeqBefore = evs[len(evs)-1].Seq
	}

	var fwd protocol.Envelope
	if rawEnv != nil {
		fwd = *rawEnv
	} else {
		fwd, _ = protocol.NewEnvelope(protocol.TypeSessionAbort, map[string]any{})
	}
	fwd.SessionID = sessionID
	fwd.RunnerID = runnerID
	if err := rc.waitReady(ctx); err != nil {
		return s.finalizeSessionInterrupted(ctx, sessionID, runnerID, "aborted_offline")
	}
	_ = rc.sendJSON(ctx, fwd)

	timeout := s.effectiveAbortFallbackTimeout()
	go func() {
		time.Sleep(timeout)
		bgCtx := context.Background()
		sessAfter, err := s.store.GetSession(bgCtx, sessionID)
		if err != nil || sessAfter == nil || sessAfter.Status != "running" {
			return
		}
		evsAfter, _ := s.store.ListSessionEventsAfter(bgCtx, sessionID, lastSeqBefore)
		if len(evsAfter) == 0 {
			s.finalizeSessionInterrupted(bgCtx, sessionID, runnerID, "aborted_timeout")
		}
	}()
	return false
}

func (s *Server) handleClientAbort(ctx context.Context, cc *clientConn, env protocol.Envelope) {
	sessionID := strings.TrimSpace(env.SessionID)
	if sessionID == "" {
		return
	}
	if pp := s.cancelPendingPrompt(sessionID); pp != nil {
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			s.finalizeCanceledPendingPrompt(bgCtx, sessionID, pp)
		}()
		return
	}
	// Fast path: runner already online -> forward synchronously to preserve ordering
	// with subsequent frames (e.g. Stop followed immediately by a new prompt).
	runnerID := env.RunnerID
	if sess, err := s.store.GetSession(ctx, sessionID); err == nil && sess != nil && sess.RunnerID != "" {
		runnerID = sess.RunnerID
	}
	s.mu.RLock()
	rc := s.runners[runnerID]
	s.mu.RUnlock()
	if rc != nil {
		_ = s.abortSession(ctx, sessionID, runnerID, &env)
		return
	}
	abortEnv := env
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = s.abortSession(bgCtx, sessionID, abortEnv.RunnerID, &abortEnv)
	}()
}

func (s *Server) forwardControlToRunner(ctx context.Context, cc *clientConn, env protocol.Envelope) {
	runnerID := env.RunnerID
	if env.Type == protocol.TypeApprovalResolve {
		var p protocol.ApprovalResolvePayload
		if json.Unmarshal(env.Payload, &p) == nil {
			if p.ApprovalID != "" {
				s.mu.Lock()
				route, ok := s.approvalRoutes[p.ApprovalID]
				if ok {
					delete(s.approvalRoutes, p.ApprovalID)
				}
				s.mu.Unlock()
				if ok {
					runnerID = route.TargetRunnerID
					env.RunnerID = route.TargetRunnerID
					if route.ChildSessionID != "" {
						env.SessionID = route.ChildSessionID
					}
				}
			}
			if p.TargetRunnerID != "" {
				runnerID = p.TargetRunnerID
				env.RunnerID = p.TargetRunnerID
			}
			if p.ChildSessionID != "" {
				env.SessionID = p.ChildSessionID
			}
		}
	} else if env.Type == protocol.TypeUIResolve {
		var p protocol.UIResolvePayload
		if json.Unmarshal(env.Payload, &p) == nil {
			if p.RequestID != "" {
				s.mu.Lock()
				route, ok := s.uiPromptRoutes[p.RequestID]
				if ok {
					delete(s.uiPromptRoutes, p.RequestID)
				}
				s.mu.Unlock()
				if ok {
					runnerID = route.TargetRunnerID
					env.RunnerID = route.TargetRunnerID
					if route.ChildSessionID != "" {
						env.SessionID = route.ChildSessionID
					}
				}
			}
			if p.TargetRunnerID != "" {
				runnerID = p.TargetRunnerID
				env.RunnerID = p.TargetRunnerID
			}
			if p.ChildSessionID != "" {
				env.SessionID = p.ChildSessionID
			}
		}
	}

	if env.SessionID != "" {
		if sess, err := s.store.GetSession(ctx, env.SessionID); err == nil && sess != nil && sess.RunnerID != "" {
			runnerID = sess.RunnerID
		}
	}
	s.mu.RLock()
	rc := s.runners[runnerID]
	s.mu.RUnlock()
	if rc == nil {
		if isAutoConnectControlFrame(env.Type) {
			queuedEnv := env
			cc.goOrdered(func() {
				dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if done := s.pendingPromptDone(queuedEnv.SessionID); done != nil {
					select {
					case <-done:
					case <-dctx.Done():
						return
					}
				}
				s.mu.RLock()
				rc := s.runners[runnerID]
				s.mu.RUnlock()
				if rc == nil {
					if err := s.ensureRunnerOnline(dctx, runnerID); err != nil {
						errEnv, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": err.Error()})
						errEnv.ReplyTo = queuedEnv.ID
						errEnv.SessionID = queuedEnv.SessionID
						_ = cc.sendJSON(context.Background(), errEnv)
						return
					}
					s.mu.RLock()
					rc = s.runners[runnerID]
					s.mu.RUnlock()
				}
				if rc == nil {
					errEnv, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": "runner offline"})
					errEnv.ReplyTo = queuedEnv.ID
					errEnv.SessionID = queuedEnv.SessionID
					_ = cc.sendJSON(context.Background(), errEnv)
					return
				}
				if err := rc.waitReady(dctx); err != nil {
					errEnv, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": "runner connection not ready"})
					errEnv.ReplyTo = queuedEnv.ID
					errEnv.SessionID = queuedEnv.SessionID
					_ = cc.sendJSON(context.Background(), errEnv)
					return
				}
				_ = rc.sendJSON(dctx, queuedEnv)
			})
			return
		}
		errEnv, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": "runner offline"})
		errEnv.ReplyTo = env.ID
		_ = cc.sendJSON(ctx, errEnv)
		return
	}
	if err := rc.waitReady(ctx); err != nil {
		errEnv, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": "runner connection not ready"})
		errEnv.ReplyTo = env.ID
		_ = cc.sendJSON(ctx, errEnv)
		return
	}
	_ = rc.sendJSON(ctx, env)
}

// isAutoConnectControlFrame reports whether a client control frame should trigger
// Server -> Runner active-dial auto-connect when the runner is currently offline.
func isAutoConnectControlFrame(envType string) bool {
	switch envType {
	case protocol.TypeSessionSteer, protocol.TypeSessionFollowUp, protocol.TypeSessionBgTaskStop,
		protocol.TypeSessionConfig, protocol.TypeApprovalResolve, protocol.TypeUIResolve:
		return true
	default:
		return false
	}
}

func (s *Server) proxyClientRPC(ctx context.Context, cc *clientConn, env protocol.Envelope) {
	timeout := 15 * time.Second
	if env.Type == protocol.TypeWorkspaceReq {
		// fs_upload carries a base64 file chunk, which can take longer than a metadata RPC on slow links.
		var wr struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(env.Payload, &wr) == nil && wr.Action == "fs_upload" {
			timeout = 2 * time.Minute
		}
	}
	s.proxyClientRPCWithTimeout(ctx, cc, env, timeout)
}

func (s *Server) proxyClientRPCWithTimeout(ctx context.Context, cc *clientConn, env protocol.Envelope, timeout time.Duration) {
	runnerID := env.RunnerID
	if runnerID == "" && env.SessionID != "" {
		if sess, err := s.store.GetSession(ctx, env.SessionID); err == nil {
			runnerID = sess.RunnerID
		}
	}
	if env.Type == protocol.TypeBrowserControl {
		var bc struct {
			Action string `json:"action"`
			TabID  string `json:"tab_id"`
		}
		if json.Unmarshal(env.Payload, &bc) == nil && bc.TabID != "" {
			if bc.Action == "stream_start" {
				cc.subMu.Lock()
				cc.browserAttached[bc.TabID] = true
				cc.subMu.Unlock()
				if runnerID != "" {
					s.mu.Lock()
					s.browserToRunner[bc.TabID] = runnerID
					s.mu.Unlock()
				}
			} else if bc.Action == "stream_stop" || bc.Action == "close_tab" {
				cc.subMu.Lock()
				delete(cc.browserAttached, bc.TabID)
				cc.subMu.Unlock()
			}
		}
	}
	if env.Type == protocol.TypeDisplaySessionStop {
		var stopReq struct {
			StreamID string `json:"stream_id"`
		}
		if json.Unmarshal(env.Payload, &stopReq) == nil && stopReq.StreamID != "" {
			cc.subMu.Lock()
			delete(cc.computerAttached, stopReq.StreamID)
			cc.subMu.Unlock()
		}
	}
	if env.Type == protocol.TypeComputerControl {
		var ccReq struct {
			Action   string `json:"action"`
			StreamID string `json:"stream_id"`
		}
		if json.Unmarshal(env.Payload, &ccReq) == nil && ccReq.StreamID != "" {
			if ccReq.Action == "stream_start" {
				cc.subMu.Lock()
				cc.computerAttached[ccReq.StreamID] = true
				cc.subMu.Unlock()
				if runnerID != "" {
					s.mu.Lock()
					s.computerToRunner[ccReq.StreamID] = runnerID
					s.mu.Unlock()
				}
			} else if ccReq.Action == "stream_stop" {
				cc.subMu.Lock()
				delete(cc.computerAttached, ccReq.StreamID)
				cc.subMu.Unlock()
			}
		}
	}
	resp, err := s.callRunnerRPC(ctx, runnerID, env, timeout)
	if err != nil {
		errEnv, _ := protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": err.Error()})
		errEnv.ReplyTo = env.ID
		_ = cc.sendJSON(ctx, errEnv)
		return
	}
	if resp.Type == protocol.TypePTYOpened {
		var p struct {
			PTYID   string `json:"pty_id"`
			History []byte `json:"history,omitempty"`
		}
		if json.Unmarshal(resp.Payload, &p) == nil && p.PTYID != "" {
			cc.subMu.Lock()
			cc.ptyAttached[p.PTYID] = true
			cc.subMu.Unlock()
		}
	}
	if resp.Type == protocol.TypeBrowserState {
		var st struct {
			ActiveTabID string `json:"active_tab_id"`
			Tabs        []struct {
				TabID string `json:"tab_id"`
			} `json:"tabs"`
		}
		if json.Unmarshal(resp.Payload, &st) == nil {
			if runnerID != "" {
				s.mu.Lock()
				for _, tab := range st.Tabs {
					if tab.TabID != "" {
						s.browserToRunner[tab.TabID] = runnerID
					}
				}
				s.mu.Unlock()
			}
			var bcReq struct {
				Action string `json:"action"`
			}
			if env.Type == protocol.TypeBrowserControl && json.Unmarshal(env.Payload, &bcReq) == nil && bcReq.Action == "stream_start" && st.ActiveTabID != "" {
				cc.subMu.Lock()
				cc.browserAttached[st.ActiveTabID] = true
				cc.subMu.Unlock()
			}
		}
	}
	if resp.Type == protocol.TypeComputerState || resp.Type == protocol.TypeDisplayState {
		var st struct {
			StreamID string `json:"stream_id"`
		}
		if json.Unmarshal(resp.Payload, &st) == nil && st.StreamID != "" {
			if runnerID != "" {
				s.mu.Lock()
				s.computerToRunner[st.StreamID] = runnerID
				s.mu.Unlock()
			}
			var ccReq struct {
				Action string `json:"action"`
			}
			isStart := env.Type == protocol.TypeDisplaySessionStart ||
				(env.Type == protocol.TypeComputerControl && json.Unmarshal(env.Payload, &ccReq) == nil && ccReq.Action == "stream_start")
			if isStart {
				cc.subMu.Lock()
				cc.computerAttached[st.StreamID] = true
				cc.subMu.Unlock()
			}
		}
	}
	resp.ReplyTo = env.ID
	_ = cc.sendJSON(ctx, resp)
}

func (s *Server) forwardBinaryFromClient(ctx context.Context, cc *clientConn, frame []byte) {
	op, ptyID, _, err := protocol.DecodePTYBinaryFrame(frame)
	if err != nil || op != protocol.PTYBinaryStdin {
		return
	}
	cc.subMu.Lock()
	cc.ptyAttached[ptyID] = true
	cc.subMu.Unlock()

	s.mu.RLock()
	runnerID := s.ptyToRunner[ptyID]
	rc := s.runners[runnerID]
	s.mu.RUnlock()
	if rc != nil {
		_ = rc.sendBinary(ctx, frame)
	}
}

func (s *Server) forwardBinaryFromRunner(ctx context.Context, runnerID string, frame []byte) {
	op, streamID, _, err := protocol.DecodePTYBinaryFrame(frame)
	if err != nil {
		return
	}
	switch op {
	case protocol.PTYBinaryStdout:
		s.mu.Lock()
		s.ptyToRunner[streamID] = runnerID
		clients := make([]*clientConn, 0, len(s.clients))
		for _, c := range s.clients {
			clients = append(clients, c)
		}
		s.mu.Unlock()

		for _, c := range clients {
			c.subMu.RLock()
			attached := c.ptyAttached[streamID]
			c.subMu.RUnlock()
			if attached {
				_ = c.sendBinary(ctx, frame)
			}
		}

	case protocol.BrowserBinaryScreencast:
		s.mu.Lock()
		s.browserToRunner[streamID] = runnerID
		clients := make([]*clientConn, 0, len(s.clients))
		for _, c := range s.clients {
			clients = append(clients, c)
		}
		s.mu.Unlock()

		for _, c := range clients {
			c.subMu.RLock()
			attached := c.browserAttached[streamID]
			c.subMu.RUnlock()
			if attached {
				_ = c.sendBinary(ctx, frame)
			}
		}

	case protocol.ComputerBinaryScreencast:
		s.mu.Lock()
		s.computerToRunner[streamID] = runnerID
		clients := make([]*clientConn, 0, len(s.clients))
		for _, c := range s.clients {
			clients = append(clients, c)
		}
		s.mu.Unlock()

		for _, c := range clients {
			c.subMu.RLock()
			attached := c.computerAttached[streamID]
			c.subMu.RUnlock()
			if attached {
				_ = c.sendBinary(ctx, frame)
			}
		}
	}
}

func (s *Server) broadcastSessionEvent(ctx context.Context, sessionID string, env protocol.Envelope) {
	if env.Type == protocol.TypeSessionEvent && len(env.Payload) > 0 {
		var ev store.SessionEvent
		if json.Unmarshal(env.Payload, &ev) == nil {
			if ev.SessionID == "" {
				ev.SessionID = sessionID
			}
			s.notifySessionEventSubscribers(sessionID, ev)
		}
	}

	// Check if this is a subagent child session; only push full deltas to clients explicitly subscribed to sessionID!
	isChild := false
	if sess, err := s.store.GetSession(ctx, sessionID); err == nil && sess.ParentSessionID != "" {
		isChild = true
	}

	s.mu.RLock()
	clients := make([]*clientConn, 0, len(s.clients))
	for _, c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.RUnlock()

	for _, c := range clients {
		c.subMu.RLock()
		directSub := c.subscribed[sessionID]
		wildcard := c.subscribed["*"]
		c.subMu.RUnlock()

		if directSub || (!isChild && wildcard) {
			_ = c.sendJSON(ctx, env)
		}
	}
}

func (s *Server) broadcastRunnerStatus(ctx context.Context, runnerID, status string) {
	env, _ := protocol.NewEnvelope(protocol.TypeRunnerStatus, map[string]string{
		"runner_id": runnerID,
		"status":    status,
	})
	env.RunnerID = runnerID
	s.broadcastToAllClients(ctx, env)
}

func (s *Server) broadcastToAllClients(ctx context.Context, env protocol.Envelope) {
	s.mu.RLock()
	clients := make([]*clientConn, 0, len(s.clients))
	for _, c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.RUnlock()

	for _, c := range clients {
		_ = c.sendJSON(ctx, env)
	}
}

func (s *Server) emitClientNotification(ctx context.Context, payload protocol.ClientNotificationPayload) {
	if strings.TrimSpace(payload.SessionID) == "" || strings.TrimSpace(payload.Kind) == "" {
		return
	}
	env, err := protocol.NewEnvelope(protocol.TypeClientNotify, payload)
	if err != nil {
		return
	}
	env.SessionID = payload.SessionID
	env.RunnerID = payload.RunnerID
	s.broadcastToAllClients(ctx, env)

	if s.appPluginHost != nil {
		title := strings.TrimSpace(payload.Title)
		body := strings.TrimSpace(payload.Body)
		if title == "" {
			switch payload.Kind {
			case "task_completed":
				title = "Task completed"
			case "approval":
				title = "Approval required"
				if body == "" && strings.TrimSpace(payload.ToolName) != "" {
					body = "Tool: " + strings.TrimSpace(payload.ToolName)
				}
			case "question":
				title = "Input needed"
			case "plan_approval":
				title = "Plan ready for review"
			default:
				title = "Notification"
			}
		}
		runnerName := ""
		if strings.TrimSpace(payload.RunnerID) != "" {
			if r, rErr := s.store.GetRunner(ctx, payload.RunnerID); rErr == nil && r != nil {
				runnerName = r.Name
			}
		}
		s.appPluginHost.DispatchNotificationAsync(appplugin.NotifyMessage{
			Kind:         payload.Kind,
			Title:        title,
			Body:         body,
			SessionID:    payload.SessionID,
			SessionTitle: payload.SessionTitle,
			RunnerName:   runnerName,
		})
	}
}

func (s *Server) maybeEmitSessionNotification(ctx context.Context, runnerID string, ev store.SessionEvent) {
	switch ev.EventType {
	case "agent_start":
		s.mu.Lock()
		delete(s.planNotifiedSess, ev.SessionID)
		s.mu.Unlock()
		return
	case "agent_end", "ui_prompt_requested", "approval_requested", "tool_execution_end":
	default:
		return
	}

	sessionTitle := ""
	if sess, err := s.store.GetSession(ctx, ev.SessionID); err == nil && sess != nil {
		if sess.ParentSessionID != "" {
			return
		}
		sessionTitle = strings.TrimSpace(sess.Title)
	}

	var inner struct {
		Error      string `json:"error,omitempty"`
		ToolCallID string `json:"tool_call_id,omitempty"`
		ToolName   string `json:"tool_name,omitempty"`
		ToolResult *struct {
			IsError bool `json:"is_error,omitempty"`
		} `json:"tool_result,omitempty"`
		ApprovalID string                           `json:"approval_id,omitempty"`
		UIPrompt   *protocol.UIPromptRequestPayload `json:"ui_prompt,omitempty"`
	}
	_ = json.Unmarshal(ev.Payload, &inner)

	switch ev.EventType {
	case "tool_execution_end":
		if inner.ToolName == "exit_plan_mode" && (inner.ToolResult == nil || !inner.ToolResult.IsError) {
			s.mu.Lock()
			s.planNotifiedSess[ev.SessionID] = true
			s.mu.Unlock()
			s.emitClientNotification(ctx, protocol.ClientNotificationPayload{
				SessionID:    ev.SessionID,
				RunnerID:     runnerID,
				Kind:         "plan_approval",
				SessionTitle: sessionTitle,
				ToolName:     "exit_plan_mode",
				RequestID:    inner.ToolCallID,
			})
		}
	case "agent_end":
		s.mu.Lock()
		planNotified := s.planNotifiedSess[ev.SessionID]
		delete(s.planNotifiedSess, ev.SessionID)
		s.mu.Unlock()
		if planNotified {
			return
		}
		if strings.Contains(strings.ToLower(inner.Error), "cancel") {
			return
		}
		s.emitClientNotification(ctx, protocol.ClientNotificationPayload{
			SessionID:    ev.SessionID,
			RunnerID:     runnerID,
			Kind:         "task_completed",
			SessionTitle: sessionTitle,
			Body:         strings.TrimSpace(inner.Error),
		})
	case "ui_prompt_requested":
		reqID := ""
		title := ""
		body := ""
		if inner.UIPrompt != nil {
			reqID = strings.TrimSpace(inner.UIPrompt.RequestID)
			title = strings.TrimSpace(inner.UIPrompt.Title)
			body = strings.TrimSpace(inner.UIPrompt.Message)
			if body == "" && len(inner.UIPrompt.Options) > 0 {
				limit := len(inner.UIPrompt.Options)
				if limit > 3 {
					limit = 3
				}
				body = strings.Join(inner.UIPrompt.Options[:limit], " / ")
			}
		}
		s.emitClientNotification(ctx, protocol.ClientNotificationPayload{
			SessionID:    ev.SessionID,
			RunnerID:     runnerID,
			Kind:         "question",
			SessionTitle: sessionTitle,
			Title:        title,
			Body:         body,
			RequestID:    reqID,
		})
	case "approval_requested":
		s.emitClientNotification(ctx, protocol.ClientNotificationPayload{
			SessionID:    ev.SessionID,
			RunnerID:     runnerID,
			Kind:         "approval",
			SessionTitle: sessionTitle,
			ToolName:     inner.ToolName,
			RequestID:    inner.ApprovalID,
		})
	}
}

// parseCronSessionJobID extracts <jobID> from session IDs formatted as "sess_cron_<jobID>_<unixNano>".
func parseCronSessionJobID(sessionID string) string {
	if !strings.HasPrefix(sessionID, "sess_cron_") {
		return ""
	}
	rest := strings.TrimPrefix(sessionID, "sess_cron_")
	idx := strings.LastIndex(rest, "_")
	if idx <= 0 || idx+1 >= len(rest) {
		return ""
	}
	tsPart := rest[idx+1:]
	for i := 0; i < len(tsPart); i++ {
		if tsPart[i] < '0' || tsPart[i] > '9' {
			return ""
		}
	}
	return rest[:idx]
}
