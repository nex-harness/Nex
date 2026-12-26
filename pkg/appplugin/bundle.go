package appplugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"

	"github.com/nex-harness/nex/pkg/protocol"
)

// BuildRunnerBundle constructs a Runner-targeted PluginBundleSync for pluginID,
// compiling runner_entry JS and reading bundled workflows and skills when enabled.
func (h *Host) BuildRunnerBundle(ctx context.Context, pluginID string) (*protocol.PluginBundleSync, error) {
	rec, m, err := h.LoadPluginAndManifest(ctx, pluginID)
	if err != nil {
		return nil, err
	}

	provides := append([]string(nil), rec.Provides...)
	if len(provides) == 0 {
		provides = append([]string(nil), m.Provides...)
	}

	bundle := &protocol.PluginBundleSync{
		ID:          rec.ID,
		Name:        rec.Name,
		Version:     rec.Version,
		Runtime:     rec.Runtime,
		Builtin:     rec.Builtin,
		Provides:    provides,
		Permissions: append([]string(nil), m.Permissions...),
		Enabled:     rec.Enabled,
		Config:      ApplyConfigDefaults(m, rec.Config),
	}

	if !rec.Enabled || rec.Builtin {
		return bundle, nil
	}

	if m.RunnerEntry != "" && rec.InstallDir != "" {
		compiled, cErr := compilePluginScript(filepath.Join(rec.InstallDir, filepath.FromSlash(m.RunnerEntry)))
		if cErr != nil {
			return nil, cErr
		}
		sum := sha256.Sum256([]byte(compiled))
		bundle.RunnerJS = compiled
		bundle.RunnerJSHash = hex.EncodeToString(sum[:])
	}

	for _, wf := range m.Workflows {
		body := wf.Body
		if wf.Entry != "" && rec.InstallDir != "" {
			raw, rErr := os.ReadFile(filepath.Join(rec.InstallDir, filepath.FromSlash(wf.Entry)))
			if rErr != nil {
				return nil, rErr
			}
			body = string(raw)
		}
		kind := wf.Kind
		if kind == "" {
			kind = "prompt"
		}
		bundle.Workflows = append(bundle.Workflows, protocol.PluginWorkflowSync{
			Name:           wf.Name,
			Title:          wf.Title,
			Description:    wf.Description,
			Kind:           kind,
			Body:           body,
			ThinkingEffort: wf.ThinkingEffort,
			PermissionMode: wf.PermissionMode,
		})
	}

	for _, sk := range m.Skills {
		if sk.Entry == "" || rec.InstallDir == "" {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(rec.InstallDir, filepath.FromSlash(sk.Entry)))
		if rErr != nil {
			return nil, rErr
		}
		bundle.Skills = append(bundle.Skills, protocol.PluginSkillSync{
			Name:        sk.Name,
			Description: sk.Description,
			ContentMD:   string(raw),
		})
	}

	for _, st := range m.ServerTools {
		bundle.ServerTools = append(bundle.ServerTools, protocol.PluginServerToolSync{
			CanonicalName: CanonicalServerToolName(rec.ID, st.Name),
			PluginID:      rec.ID,
			ToolName:      st.Name,
			Description:   st.Description,
			InputSchema:   st.InputSchema,
			ReadOnly:      st.ReadOnly,
			TimeoutMS:     st.TimeoutMS,
			Keywords:      st.Keywords,
		})
	}

	return bundle, nil
}
