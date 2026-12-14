package acp

import (
	"context"
	"fmt"
)

func (c *Client) initialize(ctx context.Context) error {
	var res struct {
		ProtocolVersion int `json:"protocolVersion"`
		AgentInfo       struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"agentInfo"`
		AgentCapabilities struct {
			LoadSession        bool `json:"loadSession"`
			PromptCapabilities struct {
				Image bool `json:"image"`
				Audio bool `json:"audio"`
			} `json:"promptCapabilities"`
			MCPCapabilities struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
			SessionCapabilities struct {
				Resume *struct{} `json:"resume"`
				Load   *struct{} `json:"load"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
		AuthMethods []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	}
	params := map[string]any{
		"protocolVersion": 1, "clientInfo": map[string]string{"name": "nex", "version": "1"},
		"clientCapabilities": map[string]any{},
	}
	if err := c.Call(ctx, "initialize", params, &res); err != nil {
		return err
	}
	if res.ProtocolVersion != 1 {
		return fmt.Errorf("ACP: unsupported protocol version %d", res.ProtocolVersion)
	}
	a := res.AgentCapabilities
	c.cap = ProbeResult{Name: res.AgentInfo.Name, Version: res.AgentInfo.Version, ProtocolVersion: 1,
		Image: a.PromptCapabilities.Image, Audio: a.PromptCapabilities.Audio, HTTP: a.MCPCapabilities.HTTP,
		Load: a.LoadSession || a.SessionCapabilities.Load != nil, Resume: a.SessionCapabilities.Resume != nil}
	for _, method := range res.AuthMethods {
		c.cap.AuthMethods = append(c.cap.AuthMethods, method.ID)
	}
	return nil
}

// Probe makes no model request. A new, empty session supplies the options
// offered to the currently signed-in account, including vendor-specific IDs.
func Probe(ctx context.Context, agentID, cwd string) (ProbeResult, error) {
	c, err := Start(ctx, agentID, cwd, nil)
	if err != nil {
		return ProbeResult{}, err
	}
	defer c.Close()
	res := c.Capabilities()
	var session struct {
		ConfigOptions []struct {
			ID       string `json:"id"`
			Category string `json:"category"`
			Options  []struct {
				Value string `json:"value"`
				ID    string `json:"id"`
				Name  string `json:"name"`
			} `json:"options"`
		} `json:"configOptions"`
		Models struct {
			AvailableModels []struct {
				ModelID string `json:"modelId"`
				ID      string `json:"id"`
				Name    string `json:"name"`
			} `json:"availableModels"`
		} `json:"models"`
	}
	err = c.Call(ctx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}}, &session)
	if err != nil {
		return res, err
	}
	for _, o := range session.ConfigOptions {
		opts := make([]Option, 0, len(o.Options))
		for _, item := range o.Options {
			val := item.Value
			if val == "" {
				val = item.ID
			}
			if val != "" {
				opts = append(opts, Option{Value: val, Name: item.Name})
			}
		}
		switch {
		case o.Category == "model" || o.ID == "model":
			res.Models = opts
		case o.Category == "thought_level" || o.ID == "reasoning_effort" || o.ID == "thought_level":
			res.Efforts = opts
		}
	}
	if len(res.Models) == 0 {
		for _, m := range session.Models.AvailableModels {
			val := m.ModelID
			if val == "" {
				val = m.ID
			}
			if val != "" {
				res.Models = append(res.Models, Option{Value: val, Name: m.Name})
			}
		}
	}
	return res, nil
}
