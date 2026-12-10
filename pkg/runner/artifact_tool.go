package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/harness/workspacesync"
)

type publishArtifactTool struct {
	wiring    *DefaultRuntimeWiring
	sessionID string
}

func (t *publishArtifactTool) Name() string                      { return "publish_artifact" }
func (t *publishArtifactTool) Category() string                  { return "system" }
func (t *publishArtifactTool) IsReadOnly(_ json.RawMessage) bool { return true }

func (t *publishArtifactTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "publish_artifact",
		Category:    "system",
		Description: "Upload a build artifact, binary, screenshot, log, or report from the current workspace to the Nex Server so the parent session and Web UI can preview or download it directly.\n\n- Path is sandboxed to the current workspace directory; symlinks escaping outside the workspace and sensitive key/env files are rejected.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Path to the artifact file inside the current workspace (relative or absolute within workspace)"},
				"name": {"type": "string", "description": "Optional display filename (defaults to file basename)"},
				"kind": {"type": "string", "enum": ["binary", "screenshot", "log", "report", "other"], "description": "Artifact category for UI rendering (default 'other')"}
			},
			"required": ["path"]
		}`),
	}
}

// ResolveSandboxedArtifactPath verifies that targetPath resolves via EvalSymlinks strictly inside workspaceDir
// and points to an existing regular non-sensitive file.
func ResolveSandboxedArtifactPath(workspaceDir, targetPath string) (string, error) {
	if strings.TrimSpace(workspaceDir) == "" {
		return "", errors.New("workspace directory is empty")
	}
	if strings.TrimSpace(targetPath) == "" {
		return "", errors.New("path is required")
	}
	realRoot, err := filepath.EvalSymlinks(workspaceDir)
	if err != nil {
		realRoot, err = filepath.Abs(workspaceDir)
		if err != nil {
			return "", err
		}
	}
	realRoot = filepath.Clean(realRoot)

	candidate := targetPath
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(realRoot, candidate)
	}
	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("artifact path unavailable: %w", err)
	}
	realTarget = filepath.Clean(realTarget)

	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("artifact path %q escapes workspace sandbox", targetPath)
	}
	if workspacesync.IsSensitivePath(rel) {
		return "", fmt.Errorf("refusing to publish sensitive file %q", rel)
	}
	info, err := os.Stat(realTarget)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("artifact path %q must be a regular file", targetPath)
	}
	return realTarget, nil
}

func (t *publishArtifactTool) Execute(ctx context.Context, workDir string, rawArgs json.RawMessage, _ tools.UpdateFunc) (tools.Result, error) {
	var args struct {
		Path string `json:"path"`
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tools.Result{Output: "invalid publish_artifact arguments: " + err.Error(), IsError: true}, nil
	}
	if t.wiring == nil || t.wiring.node == nil || !t.wiring.node.IsOnline() {
		return tools.Result{Output: "publish_artifact requires an online Server connection", IsError: true}, nil
	}
	safePath, err := ResolveSandboxedArtifactPath(workDir, args.Path)
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	ref, err := t.wiring.node.UploadTeamArtifact(ctx, safePath, args.Name, args.Kind, t.sessionID)
	if err != nil {
		return tools.Result{Output: err.Error(), IsError: true}, nil
	}
	if t.wiring.team != nil {
		t.wiring.team.recordSessionArtifact(t.sessionID, ref)
	}
	b, _ := json.MarshalIndent(ref, "", "  ")
	return tools.Result{Output: string(b)}, nil
}
