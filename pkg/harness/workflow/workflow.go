package workflow

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Kind distinguishes declarative Markdown prompt workflows from dynamic JS/TS code workflows.
type Kind string

const (
	KindPrompt Kind = "prompt" // Markdown template (.md) or server-managed prompt workflow
	KindCode   Kind = "code"   // Dynamic JS/TS workflow (.js / .ts) executed in goja sandbox
)

// Source indicates where a workflow definition originated.
type Source string

const (
	SourceBuiltin   Source = "builtin"
	SourcePlugin    Source = "plugin"    // Unified plugin bundle (.nexapp)
	SourceGlobal    Source = "global"    // ~/.nex/workflows/
	SourceWorkspace Source = "workspace" // <workspace>/.nex/workflows/
	SourceServer    Source = "server"    // Server-managed DB & ConfigSnapshot
)

// Definition describes a discoverable or built-in Nex workflow.
type Definition struct {
	Name           string `json:"name"`
	Title          string `json:"title,omitempty"`
	Description    string `json:"description"`
	Kind           Kind   `json:"kind"`
	Source         Source `json:"source"`
	PluginID       string `json:"plugin_id,omitempty"`
	FilePath       string `json:"file_path,omitempty"`
	Body           string `json:"body"`
	ThinkingEffort string `json:"thinking_effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
	Featured       bool   `json:"featured,omitempty"`
}

// Builtins returns the curated built-in featured workflows inspired by Antigravity / Nex patterns.
func Builtins() []Definition {
	return []Definition{
		{
			Name:        "grill-me",
			Title:       "Design Interview",
			Description: "Interrogate requirements, edge cases, data flow, and trade-offs before writing code.",
			Kind:        KindPrompt,
			Source:      SourceBuiltin,
			Featured:    true,
			Body: `You are running the **Design Interview (/grill-me)** workflow.
Do NOT write or edit code yet. Act as a pragmatic principal engineer reviewing a proposed feature or architecture before implementation.

1. First, briefly inspect the relevant files in the workspace (read-only) if the topic references an existing codebase.
2. Identify the 3–6 most critical ambiguities, edge cases, failure modes, data-flow risks, or architectural trade-offs.
3. Ask the user focused, high-leverage clarifying questions (prefer using ` + "`ask_user_question`" + ` when choices/trade-offs are clear, or concise numbered questions).
4. Once the user answers, synthesize a crisp, actionable design summary (scope, data model, edge cases, verification plan) and wait for their go-ahead before editing code.

User topic / request:
{{args}}`,
		},
		{
			Name:           "boost",
			Title:          "Deep Reasoning",
			Description:    "Temporarily elevate thinking effort for thorny bugs, subtle architecture, or deep code review.",
			Kind:           KindPrompt,
			Source:         SourceBuiltin,
			ThinkingEffort: "high",
			Featured:       true,
			Body: `You are running the **Deep Reasoning (/boost)** workflow with elevated reasoning depth.
Take extra care to:
- Verify every assumption against actual source code or runtime evidence.
- Consider at least two alternative root causes or design approaches and compare their trade-offs explicitly.
- Check concurrency, error handling, backward compatibility, and edge cases before finalizing your answer or patch.

Task:
{{args}}`,
		},
		{
			Name:        "swarm",
			Title:       "Parallel Swarm",
			Description: "Decompose a batch/homogeneous task into independent parallel worker subagents and synthesize results.",
			Kind:        KindPrompt,
			Source:      SourceBuiltin,
			Featured:    true,
			Body: `You are running the **Parallel Swarm (/swarm)** workflow (Map-Reduce parallel execution).
1. Inspect the scope of the request and break it down into independent, non-overlapping sub-tasks (e.g., per file, per package, or per module).
2. Dispatch parallel ` + "`subagent`" + ` calls (` + "`agent_type: \"explore\"`" + ` for read-only analysis, or ` + "`agent_type: \"worker\"`" + ` with ` + "`isolation: \"worktree\"`" + ` for independent code edits) so the batch runs concurrently.
3. Wait for all subagents to complete, verify consistency, resolve any integration seams, and present a concise unified summary of all results.

Batch task:
{{args}}`,
		},
		{
			Name:        "teamwork",
			Title:       "Cross-Runner Teamwork",
			Description: "Coordinate multi-machine or specialist subagents using list_runners, shared task board, workspace sync, and peer mailbox.",
			Kind:        KindPrompt,
			Source:      SourceBuiltin,
			Featured:    true,
			Body: `You are running as the **Teamwork Coordinator (/teamwork)**.
Follow this structured cross-runner orchestration workflow:
1. Call ` + "`list_runners`" + ` to discover online runners, hardware/OS/GPU/GUI capabilities, toolchains, delegation policies, and matched repositories.
2. Break the goal into clear, dependency-tracked work items on ` + "`team_task_board`" + ` (` + "`action: \"create\"`" + `) so specialists and remote runners have an auditable plan.
3. Fan out heterogeneous ` + "`subagent`" + ` tasks (` + "`target_runner_id`" + ` for cross-machine execution with ` + "`sync_mode: \"auto\"`" + `; ` + "`isolation: \"worktree\"`" + ` for concurrent local edits). Ask remote workers to claim and update their tasks on ` + "`team_task_board`" + `, upload binaries/screenshots/logs via ` + "`publish_artifact`" + `, and coordinate blockers or findings through ` + "`team_mailbox`" + `.
4. Review returned remote patches, artifacts, and ` + "`team_task_board`" + ` status; steer or follow up with ` + "`send_message`" + ` if fixes are needed, and present a clear unified summary with artifact links and next actions.

Team objective:
{{args}}`,
		},
	}
}

func preservePluginAlias(byName map[string]Definition, prev Definition) {
	if prev.Source != SourcePlugin || strings.TrimSpace(prev.PluginID) == "" {
		return
	}
	alias := prev.PluginID + ":" + prev.Name
	if _, exists := byName[alias]; !exists {
		cp := prev
		cp.Name = alias
		byName[alias] = cp
	}
}

// Discover loads workflows in precedence order:
// builtin < plugin < global (~/.nex/workflows) < workspace (<workDir>/.nex/workflows) < server.
// Conflicting plugin workflows preserve a namespaced `<plugin_id>:<name>` alias.
func Discover(workDir string, extraDefs []Definition) []Definition {
	byName := make(map[string]Definition)
	for _, b := range Builtins() {
		byName[b.Name] = b
	}

	var pluginDefs []Definition
	var serverDefs []Definition
	for _, d := range extraDefs {
		if d.Name == "" {
			continue
		}
		if d.Kind == "" {
			d.Kind = KindPrompt
		}
		if d.Source == SourcePlugin {
			pluginDefs = append(pluginDefs, d)
		} else {
			if d.Source == "" {
				d.Source = SourceServer
			}
			serverDefs = append(serverDefs, d)
		}
	}
	sort.Slice(pluginDefs, func(i, j int) bool {
		if pluginDefs[i].PluginID != pluginDefs[j].PluginID {
			return pluginDefs[i].PluginID < pluginDefs[j].PluginID
		}
		return pluginDefs[i].Name < pluginDefs[j].Name
	})

	for _, d := range pluginDefs {
		if prev, exists := byName[d.Name]; exists && prev.Source == SourcePlugin {
			preservePluginAlias(byName, prev)
			preservePluginAlias(byName, d)
		}
		byName[d.Name] = d
	}

	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, d := range scanDir(filepath.Join(home, ".nex", "workflows"), SourceGlobal) {
			if prev, exists := byName[d.Name]; exists {
				preservePluginAlias(byName, prev)
			}
			byName[d.Name] = d
		}
	}

	if strings.TrimSpace(workDir) != "" {
		for _, d := range scanDir(filepath.Join(workDir, ".nex", "workflows"), SourceWorkspace) {
			if prev, exists := byName[d.Name]; exists {
				preservePluginAlias(byName, prev)
			}
			byName[d.Name] = d
		}
	}

	for _, d := range serverDefs {
		if prev, exists := byName[d.Name]; exists {
			preservePluginAlias(byName, prev)
		}
		byName[d.Name] = d
	}

	out := make([]Definition, 0, len(byName))
	for _, d := range byName {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Featured != out[j].Featured {
			return out[i].Featured
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Find looks up a workflow by name (case-insensitive, leading '/' stripped).
// Supports `<plugin_id>:<name>` namespaced lookup for plugin-bundled workflows.
func Find(workDir string, extraDefs []Definition, name string) (Definition, bool) {
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "/"))
	if key == "" {
		return Definition{}, false
	}
	defs := Discover(workDir, extraDefs)
	for _, d := range defs {
		if strings.ToLower(d.Name) == key {
			return d, true
		}
	}
	if pid, wfName, ok := strings.Cut(key, ":"); ok && pid != "" && wfName != "" {
		for _, d := range defs {
			if d.Source == SourcePlugin && strings.ToLower(d.PluginID) == pid {
				if strings.ToLower(d.Name) == wfName || strings.ToLower(d.Name) == key {
					return d, true
				}
			}
		}
	}
	return Definition{}, false
}

// RenderPrompt expands {{args}} in a prompt workflow body.
func RenderPrompt(def Definition, args string) string {
	args = strings.TrimSpace(args)
	if strings.Contains(def.Body, "{{args}}") {
		if args == "" {
			return strings.ReplaceAll(def.Body, "{{args}}", "(no additional arguments provided)")
		}
		return strings.ReplaceAll(def.Body, "{{args}}", args)
	}
	if args == "" {
		return def.Body
	}
	return fmt.Sprintf("%s\n\n%s", strings.TrimSpace(def.Body), args)
}

func scanDir(dir string, src Source) []Definition {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Definition
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".md" && ext != ".js" && ext != ".ts" {
			continue
		}
		fullPath := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		baseName := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		def := Definition{
			Name:     sanitizeName(baseName),
			Source:   src,
			FilePath: fullPath,
		}
		if ext == ".md" {
			def.Kind = KindPrompt
			meta, body := parseFrontmatter(string(raw))
			if v := strings.TrimSpace(meta["name"]); v != "" {
				def.Name = sanitizeName(v)
			}
			def.Title = strings.TrimSpace(meta["title"])
			def.Description = strings.TrimSpace(meta["description"])
			def.ThinkingEffort = strings.TrimSpace(meta["thinking_effort"])
			def.PermissionMode = strings.TrimSpace(meta["permission_mode"])
			def.Body = strings.TrimSpace(body)
		} else {
			def.Kind = KindCode
			def.Body = string(raw)
			def.Description = extractLeadingCommentDescription(def.Body)
		}
		if def.Description == "" {
			def.Description = fmt.Sprintf("Workflow %s (%s)", def.Name, def.Kind)
		}
		if def.Name != "" {
			out = append(out, def)
		}
	}
	return out
}

func sanitizeName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "/")
	s = strings.ReplaceAll(s, " ", "-")
	return s
}

func parseFrontmatter(raw string) (map[string]string, string) {
	meta := make(map[string]string)
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return meta, normalized
	}
	rest := normalized[4:]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		return meta, normalized
	}
	header := rest[:idx]
	body := rest[idx+5:]
	for _, line := range strings.Split(header, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		meta[k] = v
	}
	return meta, body
}

func extractLeadingCommentDescription(src string) string {
	for _, line := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "//") {
			return strings.TrimSpace(strings.TrimPrefix(t, "//"))
		}
		break
	}
	return ""
}
