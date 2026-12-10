package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const defaultTeamDisconnectGrace = 60 * time.Second

type teamTaskRoute struct {
	TaskID          string
	SpawnRPCID      string
	ParentSessionID string
	ChildSessionID  string
	SourceRunnerID  string
	TargetRunnerID  string
	Status          string
	DisconnectTimer *time.Timer
}

type interactionRoute struct {
	ChildSessionID  string
	ParentSessionID string
	TargetRunnerID  string
}

func (s *Server) effectiveTeamDisconnectGrace() time.Duration {
	if s.teamDisconnectGrace > 0 {
		return s.teamDisconnectGrace
	}
	return defaultTeamDisconnectGrace
}

func isReadOnlyRoleOrMode(agentType, permissionMode string) bool {
	at := strings.ToLower(strings.TrimSpace(agentType))
	pm := strings.ToLower(strings.TrimSpace(permissionMode))
	if pm == "read_only" {
		return true
	}
	return at == "explore" || at == "plan"
}

func normalizeGitRemoteForMatch(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimSuffix(s, "/")
	s = strings.TrimSuffix(s, ".git")
	if !strings.Contains(s, "://") {
		if at := strings.Index(s, "@"); at >= 0 {
			s = s[at+1:]
		}
		if colon := strings.Index(s, ":"); colon > 0 && !strings.Contains(s[:colon], "/") {
			s = s[:colon] + "/" + strings.TrimPrefix(s[colon+1:], "/")
		}
		return strings.ToLower(strings.TrimPrefix(s, "/"))
	}
	u, err := url.Parse(s)
	if err != nil {
		return strings.ToLower(s)
	}
	host := strings.ToLower(u.Hostname())
	p := strings.TrimPrefix(strings.TrimSuffix(u.Path, ".git"), "/")
	if host == "" {
		return strings.ToLower(p)
	}
	return host + "/" + strings.ToLower(p)
}

func (s *Server) handleTeamRunnersList(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var req protocol.TeamRunnersListPayload
	_ = json.Unmarshal(env.Payload, &req)
	reqRemoteNorm := normalizeGitRemoteForMatch(req.RepoRemoteURL)

	list, err := s.store.ListRunners(ctx)
	if err != nil {
		reply, _ := protocol.NewEnvelope(protocol.TypeTeamRunnersResult, protocol.TeamRunnersResultPayload{
			Error: err.Error(),
		})
		reply.ReplyTo = env.ID
		_ = rc.sendJSON(ctx, reply)
		return
	}

	s.mu.RLock()
	onlineIDs := make(map[string]bool, len(s.runners))
	for id := range s.runners {
		onlineIDs[id] = true
	}
	s.mu.RUnlock()

	out := make([]protocol.TeamRunnerInfo, 0, len(list))
	for _, r := range list {
		meta := s.getRunnerRuntimeMetaCopy(r.ID)
		status := "offline"
		if onlineIDs[r.ID] {
			status = "online"
		}
		var latencyMS int64
		var envProf *protocol.RunnerEnvironmentProfile
		if meta != nil {
			if status == "online" && meta.LatencyMS != nil {
				latencyMS = *meta.LatencyMS
			}
			envProf = meta.Environment
		}
		matchedRepoPath := ""
		if reqRemoteNorm != "" && envProf != nil {
			for _, repo := range envProf.KnownRepos {
				if normalizeGitRemoteForMatch(repo.RemoteURL) == reqRemoteNorm {
					matchedRepoPath = repo.Path
					break
				}
			}
		}
		pol := r.DelegationPolicy
		if pol == "" {
			pol = "allow"
		}
		out = append(out, protocol.TeamRunnerInfo{
			RunnerID:         r.ID,
			Name:             r.Name,
			Description:      r.Description,
			Tags:             append([]string(nil), r.Tags...),
			Status:           status,
			LatencyMS:        latencyMS,
			DelegationPolicy: pol,
			WorkspaceDefault: r.WorkspaceDefault,
			MatchedRepoPath:  matchedRepoPath,
			Environment:      envProf,
		})
	}

	// Sort online first, then by name/id for deterministic output.
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Status == "online") != (out[j].Status == "online") {
			return out[i].Status == "online"
		}
		return out[i].RunnerID < out[j].RunnerID
	})

	reply, _ := protocol.NewEnvelope(protocol.TypeTeamRunnersResult, protocol.TeamRunnersResultPayload{
		Runners: out,
	})
	reply.ReplyTo = env.ID
	_ = rc.sendJSON(ctx, reply)
}

func (s *Server) handleTeamSyncProbe(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var req protocol.TeamSyncProbePayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		reply, _ := protocol.NewEnvelope(protocol.TypeTeamSyncProbeResult, protocol.TeamSyncProbeResultPayload{
			Error: "invalid team.sync_probe payload: " + err.Error(),
		})
		reply.ReplyTo = env.ID
		_ = rc.sendJSON(ctx, reply)
		return
	}
	fwdEnv, err := protocol.NewEnvelope(protocol.TypeTeamSyncProbe, req)
	if err != nil {
		return
	}
	resp, err := s.callRunnerRPC(ctx, req.TargetRunnerID, fwdEnv, 10*time.Second)
	var out protocol.TeamSyncProbeResultPayload
	if err != nil {
		out = protocol.TeamSyncProbeResultPayload{RepoHash: req.RepoHash, Error: err.Error()}
	} else if uErr := json.Unmarshal(resp.Payload, &out); uErr != nil {
		out = protocol.TeamSyncProbeResultPayload{RepoHash: req.RepoHash, Error: uErr.Error()}
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeTeamSyncProbeResult, out)
	reply.ReplyTo = env.ID
	_ = rc.sendJSON(ctx, reply)
}

func (s *Server) sendTeamSpawnAckError(ctx context.Context, rc *runnerConn, replyTo, taskID, errMsg string) {
	ackEnv, _ := protocol.NewEnvelope(protocol.TypeTeamSpawnAck, protocol.TeamSpawnAckPayload{
		TaskID: taskID,
		Status: "rejected",
		Error:  errMsg,
	})
	ackEnv.ReplyTo = replyTo
	_ = rc.sendJSON(ctx, ackEnv)
}

func (s *Server) handleTeamSpawn(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var req protocol.TeamSpawnPayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		s.sendTeamSpawnAckError(ctx, rc, env.ID, "", "invalid team.spawn payload: "+err.Error())
		return
	}
	req.SourceRunnerID = rc.id
	if strings.TrimSpace(req.TaskID) == "" || strings.TrimSpace(req.TargetRunnerID) == "" {
		s.sendTeamSpawnAckError(ctx, rc, env.ID, req.TaskID, "task_id and target_runner_id are required")
		return
	}
	if req.ParentDepth >= 1 {
		s.sendTeamSpawnAckError(ctx, rc, env.ID, req.TaskID, "cross-runner subagent nesting is disabled at depth >= 1")
		return
	}

	targetRec, err := s.store.GetRunner(ctx, req.TargetRunnerID)
	if err != nil || targetRec == nil {
		s.sendTeamSpawnAckError(ctx, rc, env.ID, req.TaskID, fmt.Sprintf("target runner %q not found", req.TargetRunnerID))
		return
	}
	pol := targetRec.DelegationPolicy
	if pol == "" {
		pol = "allow"
	}
	switch pol {
	case "deny":
		s.sendTeamSpawnAckError(ctx, rc, env.ID, req.TaskID, fmt.Sprintf("target runner %q denies cross-runner delegation", req.TargetRunnerID))
		return
	case "read_only":
		if !isReadOnlyRoleOrMode(req.AgentType, req.PermissionMode) {
			s.sendTeamSpawnAckError(ctx, rc, env.ID, req.TaskID, fmt.Sprintf("target runner %q only allows read_only delegation (use agent_type 'explore' or 'plan')", req.TargetRunnerID))
			return
		}
		req.PermissionMode = "read_only"
	}

	s.mu.RLock()
	targetRC := s.runners[req.TargetRunnerID]
	s.mu.RUnlock()
	if targetRC == nil {
		s.sendTeamSpawnAckError(ctx, rc, env.ID, req.TaskID, fmt.Sprintf("target runner %q is offline", req.TargetRunnerID))
		return
	}

	s.mu.Lock()
	s.teamTasks[req.TaskID] = &teamTaskRoute{
		TaskID:          req.TaskID,
		SpawnRPCID:      env.ID,
		ParentSessionID: req.ParentSessionID,
		SourceRunnerID:  rc.id,
		TargetRunnerID:  req.TargetRunnerID,
		Status:          "spawning",
	}
	s.mu.Unlock()

	fwdEnv, _ := protocol.NewEnvelope(protocol.TypeTeamSpawn, req)
	fwdEnv.RunnerID = req.TargetRunnerID
	if err := targetRC.sendJSON(ctx, fwdEnv); err != nil {
		s.mu.Lock()
		delete(s.teamTasks, req.TaskID)
		s.mu.Unlock()
		s.sendTeamSpawnAckError(ctx, rc, env.ID, req.TaskID, "failed to deliver spawn request to target runner: "+err.Error())
	}
}

func (s *Server) handleTeamSpawnAck(ctx context.Context, _ *runnerConn, env protocol.Envelope) {
	var ack protocol.TeamSpawnAckPayload
	if err := json.Unmarshal(env.Payload, &ack); err != nil || ack.TaskID == "" {
		return
	}
	s.mu.Lock()
	route := s.teamTasks[ack.TaskID]
	if route == nil {
		s.mu.Unlock()
		return
	}
	srcRunnerID := route.SourceRunnerID
	rpcID := route.SpawnRPCID
	if ack.Error != "" || ack.Status == "rejected" {
		delete(s.teamTasks, ack.TaskID)
		if route.ChildSessionID != "" {
			delete(s.teamChildIndex, route.ChildSessionID)
		}
	} else {
		route.Status = "running"
		if ack.ChildSessionID != "" {
			route.ChildSessionID = ack.ChildSessionID
			s.teamChildIndex[ack.ChildSessionID] = ack.TaskID
		}
	}
	srcRC := s.runners[srcRunnerID]
	s.mu.Unlock()

	if srcRC == nil {
		return
	}
	fwdEnv, _ := protocol.NewEnvelope(protocol.TypeTeamSpawnAck, ack)
	fwdEnv.ReplyTo = rpcID
	fwdEnv.RunnerID = srcRunnerID
	_ = srcRC.sendJSON(ctx, fwdEnv)
}

func (s *Server) handleTeamSteer(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var steer protocol.TeamSteerPayload
	if err := json.Unmarshal(env.Payload, &steer); err != nil {
		return
	}
	targetRunnerID := steer.TargetRunnerID
	var targetRC *runnerConn
	s.mu.RLock()
	if route := s.teamTasks[steer.TaskID]; route != nil {
		if route.SourceRunnerID != rc.id {
			s.mu.RUnlock()
			return
		}
		if targetRunnerID == "" {
			targetRunnerID = route.TargetRunnerID
		}
		if steer.ChildSessionID == "" {
			steer.ChildSessionID = route.ChildSessionID
		}
	}
	targetRC = s.runners[targetRunnerID]
	s.mu.RUnlock()

	if targetRC == nil {
		return
	}
	fwdEnv, _ := protocol.NewEnvelope(protocol.TypeTeamSteer, steer)
	fwdEnv.RunnerID = targetRunnerID
	fwdEnv.SessionID = steer.ChildSessionID
	_ = targetRC.sendJSON(ctx, fwdEnv)
}

func (s *Server) handleTeamProgress(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var prog protocol.TeamProgressPayload
	if err := json.Unmarshal(env.Payload, &prog); err != nil {
		return
	}
	prog.TargetRunnerID = rc.id
	s.mu.RLock()
	route := s.teamTasks[prog.TaskID]
	var srcRC *runnerConn
	if route != nil {
		srcRC = s.runners[route.SourceRunnerID]
	}
	s.mu.RUnlock()
	if srcRC == nil {
		return
	}
	fwdEnv, _ := protocol.NewEnvelope(protocol.TypeTeamProgress, prog)
	fwdEnv.RunnerID = route.SourceRunnerID
	_ = srcRC.sendJSON(ctx, fwdEnv)
}

func (s *Server) handleTeamResult(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var res protocol.TeamResultPayload
	if err := json.Unmarshal(env.Payload, &res); err != nil {
		return
	}
	res.TargetRunnerID = rc.id

	s.mu.Lock()
	route := s.teamTasks[res.TaskID]
	var srcRC *runnerConn
	var srcRunnerID string
	if route != nil {
		srcRunnerID = route.SourceRunnerID
		srcRC = s.runners[srcRunnerID]
		if route.DisconnectTimer != nil {
			route.DisconnectTimer.Stop()
			route.DisconnectTimer = nil
		}
		delete(s.teamTasks, res.TaskID)
		if route.ChildSessionID != "" {
			delete(s.teamChildIndex, route.ChildSessionID)
		}
	}
	s.mu.Unlock()

	if srcRC == nil {
		return
	}
	fwdEnv, _ := protocol.NewEnvelope(protocol.TypeTeamResult, res)
	fwdEnv.RunnerID = srcRunnerID
	_ = srcRC.sendJSON(ctx, fwdEnv)
}

func (s *Server) onRunnerConnectedTeamTasks(runnerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, route := range s.teamTasks {
		if route.TargetRunnerID == runnerID && route.DisconnectTimer != nil {
			route.DisconnectTimer.Stop()
			route.DisconnectTimer = nil
		}
	}
}

func (s *Server) onRunnerDisconnectedTeamTasks(runnerID string) {
	grace := s.effectiveTeamDisconnectGrace()
	s.mu.Lock()
	defer s.mu.Unlock()
	for taskID, route := range s.teamTasks {
		if route.TargetRunnerID != runnerID {
			continue
		}
		if route.DisconnectTimer != nil {
			route.DisconnectTimer.Stop()
		}
		tid := taskID
		parentID := route.ParentSessionID
		childID := route.ChildSessionID
		srcRunnerID := route.SourceRunnerID
		route.DisconnectTimer = time.AfterFunc(grace, func() {
			s.finalizeDisconnectedTeamTask(tid, parentID, childID, runnerID, srcRunnerID)
		})
	}
}

func (s *Server) finalizeDisconnectedTeamTask(taskID, parentID, childID, targetRunnerID, srcRunnerID string) {
	s.mu.Lock()
	// Check if runner came back online or task already finished.
	if s.runners[targetRunnerID] != nil {
		if route := s.teamTasks[taskID]; route != nil {
			route.DisconnectTimer = nil
		}
		s.mu.Unlock()
		return
	}
	route := s.teamTasks[taskID]
	if route == nil {
		s.mu.Unlock()
		return
	}
	delete(s.teamTasks, taskID)
	if route.ChildSessionID != "" {
		delete(s.teamChildIndex, route.ChildSessionID)
	}
	srcRC := s.runners[srcRunnerID]
	s.mu.Unlock()

	bgCtx := context.Background()
	if childID != "" {
		s.finalizeSessionInterrupted(bgCtx, childID, targetRunnerID, "runner_disconnected")
	}
	if srcRC != nil {
		resEnv, _ := protocol.NewEnvelope(protocol.TypeTeamResult, protocol.TeamResultPayload{
			TaskID:          taskID,
			ParentSessionID: parentID,
			ChildSessionID:  childID,
			TargetRunnerID:  targetRunnerID,
			Status:          "failed",
			Error:           fmt.Sprintf("target runner %q disconnected before task completion", targetRunnerID),
		})
		resEnv.RunnerID = srcRunnerID
		_ = srcRC.sendJSON(bgCtx, resEnv)
	}
}

func (s *Server) handleTeamBoardOp(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var req protocol.TeamBoardOpPayload
	var res protocol.TeamBoardResultPayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		res.Error = "invalid team.board_op payload: " + err.Error()
		reply, _ := protocol.NewEnvelope(protocol.TypeTeamBoardResult, res)
		reply.ReplyTo = env.ID
		_ = rc.sendJSON(ctx, reply)
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "create":
		task, err := s.store.CreateTeamTask(ctx, store.TeamTaskRecord{
			ID:                req.TaskID,
			RootSessionID:     req.RootSessionID,
			Title:             req.Title,
			Description:       req.Description,
			Status:            req.Status,
			AssigneeRunnerID:  req.AssigneeRunnerID,
			AssigneeSessionID: req.AssigneeSessionID,
			DependsOn:         req.DependsOn,
			ResultSummary:     req.ResultSummary,
		})
		if err != nil {
			res.Error = err.Error()
		} else {
			res.OK = true
			res.Task = task
		}
	case "claim":
		inProgress := "in_progress"
		runnerID := req.AssigneeRunnerID
		if runnerID == "" {
			runnerID = rc.id
		}
		task, err := s.store.UpdateTeamTask(ctx, req.TaskID, &inProgress, &runnerID, &req.AssigneeSessionID, nil)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.OK = true
			res.Task = task
		}
	case "update":
		var stPtr, rPtr, sPtr, sumPtr *string
		if strings.TrimSpace(req.Status) != "" {
			v := req.Status
			stPtr = &v
		}
		if req.AssigneeRunnerID != "" {
			v := req.AssigneeRunnerID
			rPtr = &v
		}
		if req.AssigneeSessionID != "" {
			v := req.AssigneeSessionID
			sPtr = &v
		}
		if req.ResultSummary != "" {
			v := req.ResultSummary
			sumPtr = &v
		}
		task, err := s.store.UpdateTeamTask(ctx, req.TaskID, stPtr, rPtr, sPtr, sumPtr)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.OK = true
			res.Task = task
		}
	case "list":
		tasks, err := s.store.ListTeamTasks(ctx, req.RootSessionID)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.OK = true
			res.Tasks = tasks
		}
	default:
		res.Error = fmt.Sprintf("unsupported team.board_op action %q", req.Action)
	}

	reply, _ := protocol.NewEnvelope(protocol.TypeTeamBoardResult, res)
	reply.ReplyTo = env.ID
	_ = rc.sendJSON(ctx, reply)
}

func (s *Server) handleTeamMailboxOp(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var req protocol.TeamMailboxOpPayload
	var res protocol.TeamMailboxResultPayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		res.Error = "invalid team.mailbox_op payload: " + err.Error()
		reply, _ := protocol.NewEnvelope(protocol.TypeTeamMailboxResult, res)
		reply.ReplyTo = env.ID
		_ = rc.sendJSON(ctx, reply)
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "send":
		fromRunner := req.FromRunnerID
		if fromRunner == "" {
			fromRunner = rc.id
		}
		msg, err := s.store.SendTeamMail(ctx, store.TeamMailRecord{
			ID:            req.MailID,
			RootSessionID: req.RootSessionID,
			FromSessionID: req.FromSessionID,
			FromRunnerID:  fromRunner,
			ToSessionID:   req.ToSessionID,
			ToRole:        req.ToRole,
			Subject:       req.Subject,
			Body:          req.Body,
		})
		if err != nil {
			res.Error = err.Error()
		} else {
			res.OK = true
			res.Message = msg
		}
	case "list":
		msgs, err := s.store.ListTeamMail(ctx, req.RootSessionID, req.ToSessionID, req.ToRole, req.UnreadOnly)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.OK = true
			res.Messages = msgs
		}
	case "mark_read":
		if err := s.store.MarkTeamMailRead(ctx, req.MailID); err != nil {
			res.Error = err.Error()
		} else {
			res.OK = true
		}
	default:
		res.Error = fmt.Sprintf("unsupported team.mailbox_op action %q", req.Action)
	}

	reply, _ := protocol.NewEnvelope(protocol.TypeTeamMailboxResult, res)
	reply.ReplyTo = env.ID
	_ = rc.sendJSON(ctx, reply)
}
