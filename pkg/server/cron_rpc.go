package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func (s *Server) handleRunnerCronManage(ctx context.Context, rc *runnerConn, env protocol.Envelope) {
	var req protocol.CronManagePayload
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		reply, _ := protocol.NewEnvelope(protocol.TypeError, map[string]any{"error": "invalid cron.manage payload"})
		reply.ReplyTo = env.ID
		_ = rc.sendJSON(ctx, reply)
		return
	}

	replyErr := func(msg string) {
		reply, _ := protocol.NewEnvelope(protocol.TypeError, map[string]any{"error": msg})
		reply.ReplyTo = env.ID
		_ = rc.sendJSON(ctx, reply)
	}
	replyOK := func(payload any) {
		reply, _ := protocol.NewEnvelope(protocol.TypeCronManage, payload)
		reply.ReplyTo = env.ID
		_ = rc.sendJSON(ctx, reply)
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	target := strings.TrimSpace(req.Job.RunnerID)
	if target == "" {
		target = rc.id
	}
	if target != rc.id {
		r, err := s.store.GetRunner(ctx, target)
		if err != nil || r == nil || (r.DelegationPolicy != "" && r.DelegationPolicy != "allow") {
			replyErr(fmt.Sprintf("runner %q does not accept remote scheduling", target))
			return
		}
		// Never transfer a source workspace or credentials to another node.
		req.Job.WorkspacePath = r.WorkspaceDefault
		req.Job.CredentialIDs = nil
	}
	var found *store.CronJobRecord
	if action != "create" {
		jobs, err := s.store.ListCronJobs(ctx, target)
		if err != nil {
			replyErr(err.Error())
			return
		}
		if action == "list" {
			replyOK(map[string]any{"jobs": jobs})
			return
		}
		id := strings.TrimSpace(req.JobID)
		if id == "" {
			id = strings.TrimSpace(req.Job.ID)
		}
		for i := range jobs {
			if jobs[i].ID == id {
				found = &jobs[i]
				break
			}
		}
		if found == nil {
			replyErr(fmt.Sprintf("cron job %q not found on runner %q", id, target))
			return
		}
	}
	switch action {
	case "create", "update":
		j := req.Job
		j.RunnerID = target
		if action == "create" {
			j.ID = "cron_" + uuid.NewString()[:8]
		} else {
			j.ID = found.ID
		}
		if target != rc.id {
			if err := s.checkCronProvider(ctx, target, j.ProviderID); err != nil {
				replyErr(err.Error())
				return
			}
		}
		if strings.TrimSpace(j.CronExpr) == "" || strings.TrimSpace(j.Prompt) == "" {
			replyErr("cron_expr and prompt are required")
			return
		}
		if strings.TrimSpace(j.Title) == "" {
			j.Title = j.Prompt
			if len(j.Title) > 48 {
				j.Title = j.Title[:48]
			}
		}
		if strings.TrimSpace(j.PermissionMode) == "" {
			j.PermissionMode = "autonomous"
		}
		if action == "create" {
			j.Enabled = true
			j.Recurring = true
		}
		saved, err := s.store.UpsertCronJob(ctx, j)
		if err != nil {
			replyErr(err.Error())
			return
		}
		s.BroadcastConfigSync(ctx)
		replyOK(map[string]any{"ok": true, "job": saved})

	case "delete":
		id := found.ID
		if err := s.store.DeleteCronJob(ctx, id); err != nil {
			replyErr(err.Error())
			return
		}
		s.BroadcastConfigSync(ctx)
		replyOK(map[string]any{"ok": true, "deleted": id})

	case "run_now":
		id, targetRunner := found.ID, found.RunnerID
		if !s.isRunnerOnline(targetRunner) {
			replyErr(fmt.Sprintf("runner %q is offline", targetRunner))
			return
		}
		runEnv, _ := protocol.NewEnvelope(protocol.TypeCronRunNow, protocol.CronRunNowPayload{Job: *found})
		runEnv.RunnerID = targetRunner
		if _, err := s.callRunnerRPC(ctx, targetRunner, runEnv, 15*time.Second); err != nil {
			replyErr(err.Error())
			return
		}
		replyOK(map[string]any{"ok": true, "triggered": id, "runner_id": targetRunner})

	default:
		replyErr("unsupported action: " + req.Action)
	}
}

func (s *Server) checkCronProvider(ctx context.Context, target, provider string) error {
	snap, err := s.buildConfigSnapshot(ctx, target)
	if err != nil {
		return err
	}
	if id, ok := strings.CutPrefix(provider, "acp:"); ok {
		for _, cfg := range snap.ACPAgents {
			if cfg.AgentID == id && cfg.Enabled && cfg.RunnerID == target {
				return nil
			}
		}
	} else {
		for _, p := range snap.Providers {
			if p.Enabled && (provider == "" || p.ID == provider) {
				return nil
			}
		}
	}
	return fmt.Errorf("provider %q is unavailable on runner %q", provider, target)
}
