// Package acp connects Nex to installed Agent Client Protocol v1 programs.
package acp

import (
	"context"
	"encoding/json"
)

type Config struct {
	RunnerID string       `json:"runner_id"`
	AgentID  string       `json:"agent_id"`
	Enabled  bool         `json:"enabled"`
	Tools    []string     `json:"tools"`
	Probe    *ProbeResult `json:"probe,omitempty"`
}

type Option struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

type ProbeResult struct {
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	ProtocolVersion int      `json:"protocol_version"`
	AuthMethods     []string `json:"auth_methods"`
	Image           bool     `json:"image"`
	Audio           bool     `json:"audio"`
	HTTP            bool     `json:"http"`
	Resume          bool     `json:"resume"`
	Load            bool     `json:"load"`
	Models          []Option `json:"models"`
	Efforts         []Option `json:"efforts"`
	Error           string   `json:"error,omitempty"`
}

type Handler func(context.Context, string, json.RawMessage) (any, error)

func ValidAgent(id string) bool { return id == "grok" || id == "agy" }
