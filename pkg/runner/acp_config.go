package runner

import (
	"context"
	"encoding/json"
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
	}
	var res acp.ProbeResult
	if json.Unmarshal(env.Payload, &req) != nil || !acp.ValidAgent(req.AgentID) {
		res.Error = "unknown ACP agent"
	} else {
		probeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		var err error
		res, err = acp.Probe(probeCtx, req.AgentID, n.cfg.WorkspaceDefault)
		if err != nil {
			res.Error = err.Error()
		}
	}
	reply, _ := protocol.NewEnvelope(protocol.TypeACPProbe, res)
	reply.ReplyTo = env.ID
	_ = n.sendEnvelope(ctx, reply)
}
