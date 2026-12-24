package runner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/protocol"
)

const localACPKey = "runner.acp.agents"

func (n *Node) syncACPAgents(ctx context.Context, configs []acp.Config) {
	local := make([]acp.Config, 0, len(configs))
	for _, c := range configs {
		if c.RunnerID == n.cfg.RunnerID && c.Enabled && acp.ValidAgent(c.AgentID) {
			local = append(local, c)
		}
	}
	b, err := json.Marshal(local)
	if err == nil {
		_ = n.store.SetKVSetting(ctx, localACPKey, string(b))
	}
}

func (n *Node) acpAgentConfig(ctx context.Context, id string) (acp.Config, bool) {
	raw, err := n.store.GetKVSetting(ctx, localACPKey)
	var configs []acp.Config
	if err == nil && acp.ValidAgent(id) && json.Unmarshal([]byte(raw), &configs) == nil {
		for _, c := range configs {
			if c.RunnerID == n.cfg.RunnerID && c.AgentID == id && c.Enabled {
				return c, true
			}
		}
	}
	return acp.Config{}, false
}

func (n *Node) handleACPProbe(ctx context.Context, env protocol.Envelope) {
	var req struct {
		AgentID string `json:"agent_id"`
		Command string `json:"command,omitempty"`
	}
	var res acp.ProbeResult
	if json.Unmarshal(env.Payload, &req) != nil || !acp.ValidAgent(req.AgentID) {
		res.Error = "unknown ACP agent"
	} else {
		customCmd := req.Command
		if customCmd == "" {
			if cfg, ok := n.acpAgentConfig(ctx, req.AgentID); ok {
				customCmd = cfg.Command
			}
		}
		probeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		var err error
		res, err = acp.ProbeWithCommand(probeCtx, req.AgentID, customCmd, n.cfg.WorkspaceDefault)
		if err != nil {
			res.Error = err.Error()
		}
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeACPProbe, res)
	reply.ReplyTo = env.ID
	_ = n.sendEnvelope(ctx, reply)
}

func (n *Node) handleACPLogin(ctx context.Context, env protocol.Envelope) {
	var req struct {
		AgentID string `json:"agent_id"`
	}
	var res acp.LoginResult
	if json.Unmarshal(env.Payload, &req) != nil || !acp.ValidAgent(req.AgentID) {
		res.Error = "unknown ACP agent"
	} else {
		loginCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var err error
		res, err = acp.TriggerLogin(loginCtx, req.AgentID, n.cfg.WorkspaceDefault)
		if err != nil && res.Error == "" {
			res.Error = err.Error()
		}
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeACPLogin, res)
	reply.ReplyTo = env.ID
	_ = n.sendEnvelope(ctx, reply)
}

func (n *Node) handleACPInstall(ctx context.Context, env protocol.Envelope) {
	var req struct {
		AgentID string `json:"agent_id"`
	}
	var res acp.InstallResult
	if json.Unmarshal(env.Payload, &req) != nil || !acp.IsBuiltinAgent(req.AgentID) {
		res.Error = "automatic install is only supported for built-in ACP agents"
	} else {
		installCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		var err error
		res, err = acp.InstallAgent(installCtx, req.AgentID, n.cfg.WorkspaceDefault)
		if err != nil && res.Error == "" {
			res.Error = err.Error()
		}
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeACPInstall, res)
	reply.ReplyTo = env.ID
	_ = n.sendEnvelope(ctx, reply)
}

func (n *Node) handleACPUsage(ctx context.Context, env protocol.Envelope) {
	var req struct {
		AgentID      string `json:"agent_id"`
		Command      string `json:"command,omitempty"`
		AgentCommand string `json:"agent_command,omitempty"`
	}
	var res acp.UsageResult
	if json.Unmarshal(env.Payload, &req) != nil || !acp.ValidAgent(req.AgentID) {
		res.Error = "unknown ACP agent"
		res.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	} else {
		customCmd := strings.TrimSpace(req.Command)
		agentCmd := strings.TrimSpace(req.AgentCommand)
		if customCmd == "" || agentCmd == "" {
			if cfg, ok := n.acpAgentConfig(ctx, req.AgentID); ok {
				if customCmd == "" {
					customCmd = strings.TrimSpace(cfg.UsageCommand)
				}
				if agentCmd == "" {
					agentCmd = strings.TrimSpace(cfg.Command)
				}
			}
		}
		usageCtx, cancel := context.WithTimeout(ctx, 55*time.Second)
		defer cancel()
		res = acp.ProbeUsage(usageCtx, req.AgentID, customCmd, agentCmd, n.cfg.WorkspaceDefault)
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeACPUsage, res)
	reply.ReplyTo = env.ID
	_ = n.sendEnvelope(ctx, reply)
}

func (n *Node) handleACPImageGen(ctx context.Context, env protocol.Envelope) {
	var req protocol.ACPImageGenPayload
	var res protocol.ACPImageGenResult
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		res.Error = "invalid acp.image.gen payload: " + err.Error()
	} else if !acp.ValidAgent(req.AgentID) {
		res.Error = fmt.Sprintf("unknown ACP agent %q", req.AgentID)
	} else if cfg, ok := n.acpAgentConfig(ctx, req.AgentID); !ok {
		res.Error = fmt.Sprintf("ACP agent %q is not enabled on this runner", req.AgentID)
	} else {
		refs := make([]acp.ImageInput, 0, len(req.RefImages))
		var decErr error
		for i, r := range req.RefImages {
			if r.DataB64 == "" {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(r.DataB64)
			if err != nil {
				decErr = fmt.Errorf("invalid reference image %d: %w", i+1, err)
				break
			}
			refs = append(refs, acp.ImageInput{Data: raw, MimeType: r.MimeType})
		}
		if decErr != nil {
			res.Error = decErr.Error()
		} else {
			genCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
			defer cancel()
			out, err := acp.GenerateImage(genCtx, acp.ImageGenOptions{
				AgentID:     req.AgentID,
				Command:     cfg.Command,
				Prompt:      req.Prompt,
				RefImages:   refs,
				Size:        req.Size,
				AspectRatio: req.AspectRatio,
				Quality:     req.Quality,
				Count:       req.Count,
			})
			if err != nil {
				res.Error = err.Error()
			} else {
				for _, img := range out.Images {
					res.Images = append(res.Images, protocol.ACPImageData{
						DataB64:  base64.StdEncoding.EncodeToString(img.Data),
						MimeType: img.MimeType,
					})
				}
				res.Notes = out.Notes
			}
		}
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeACPImageGen, res)
	reply.ReplyTo = env.ID
	_ = n.sendEnvelope(ctx, reply)
}

// acpRunnersFor lists the Runner ids where the given ACP agent is enabled. ACP agents are
// installed and logged in per machine, so this is what makes cross-Runner delegation
// discoverable. Older Servers send no availability map, so fall back to local config.
func (n *Node) acpRunnersFor(ctx context.Context, agentID string) []string {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return nil
	}
	n.mu.Lock()
	avail := n.acpAvailability
	n.mu.Unlock()

	out := make([]string, 0, len(avail))
	if avail == nil {
		if n.cfg.RunnerID != "" {
			if _, ok := n.acpAgentConfig(ctx, agentID); ok {
				out = append(out, n.cfg.RunnerID)
			}
		}
		return out
	}
	for runnerID, ids := range avail {
		for _, id := range ids {
			if id == agentID {
				out = append(out, runnerID)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}
