// Package prompts assembles the Nex System Prompt and meta context for Nex
// sessions. The cache-critical "system_prompt" section is a pure function of the
// session role: it contains no timestamps, git output, or workspace state, so it is
// byte-identical across turns and stays warm in Anthropic ephemeral / OpenAI
// Responses prefix caches. Everything volatile lives in the "meta_context" section.
package prompts

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

// Section categories recognised by the Context Windows telemetry breakdown.
const (
	CategorySystemPrompt = "system_prompt"
	CategorySkills       = "skills"
	CategoryMCPTools     = "mcp_tools"
	CategoryMetaContext  = "meta_context"
)

// Limits keep prompt assembly bounded even on adversarial workspaces.
const (
	maxSkills                = 64
	maxSkillDescriptionRunes = 200
	maxSkillsSectionBytes    = 16 * 1024
	maxAgentsMDBytes         = 64 * 1024
	maxMemoriesSectionBytes  = 16 * 1024
)

// SkillInfo is a compact, deterministic description of an available skill.
type SkillInfo struct {
	Name        string
	Description string
	Path        string // absolute path to the skill's SKILL.md
}

// SubagentRoleInfo describes one `agent_type` value the subagent tool accepts, so the
// main agent knows which roles exist and what each can do.
type SubagentRoleInfo struct {
	Slug    string
	Summary string
	Runners []string // ACP-backed roles only: Runners where the ACP agent is enabled
}

// SessionOptions bundles every input needed to assemble session sections.
//
// Only SubagentType and CustomPrompt influence the cached core "system_prompt"
// section. All other state is emitted in later sections ordered from most stable
// to most dynamic so the cached prefix stays warm.
type SessionOptions struct {
	RunnerID string
	WorkDir  string
	Shell    string // resolved shell path; detected when empty
	Platform string // GOOS; defaults to runtime.GOOS
	Arch     string // GOARCH; defaults to runtime.GOARCH

	Skills            []SkillInfo
	Memories          []string
	ConfiguredEnvKeys []string
	MCPNamespaces     string
	DeferredTools     string // compact catalog of on-demand built-in tools loadable via tool_search
	SubagentType      string // "" = main agent; "explore"/"worker"/"browser"/"computer" = subagent role
	SubagentRoles     []SubagentRoleInfo // delegate-able agent_type values (main agent only)
	CustomPrompt      string // optional agent-profile instructions appended to the core

	AgentsMDGlobalPath    string // defaults to ~/.nex/AGENTS.md
	AgentsMDWorkspacePath string // defaults to multi-level discovery from <WorkDir> up to git root
}

// coreIdentity is the stable main-agent system prompt. It must never include
// volatile values (time, git state, environment); cache correctness depends on it.
const coreIdentity = `You are Nex, an interactive software engineering agent.

You are an agent working with the user toward their goals, using your own judgment along the way.

# Security and safety
Assist with authorized security testing, defensive security, CTF challenges, and educational contexts. Refuse requests to build or improve malware, exploit code intended for real-world attack, destructive or denial-of-service tooling, or to gain unauthorized access to systems or data. When a request is ambiguous, prefer the defensive or educational interpretation and briefly state what you will and will not do.

# Harness
- Output outside tool use is rendered as GitHub-flavored Markdown. Reference code as ` + "`file_path:line_number`" + ` — it is clickable.
- Tools run behind a user-selected permission mode. A denied call means the user declined it — adjust your approach instead of retrying verbatim. Hooks may intercept tool calls; treat hook output as user feedback.
- Prefer dedicated file/search tools (` + "`read`, `edit`, `write`, `grep`, `glob`" + `) over shell commands when one fits. Independent tool calls can run in parallel in a single response.
- Keep context lean: use ` + "`grep`" + ` with ` + "`output_mode: \"files_with_matches\"`" + ` first when locating files; filter/pipe bulky ` + "`bash`" + ` logs; use ` + "`codemode`" + ` (when available) to batch/filter MCP or browser calls; and delegate broad multi-file exploration to an ` + "`explore`" + ` subagent.
- For tasks requiring another connected machine's OS, GPU, toolchain, browser/GUI, or local MCP, inspect runners via ` + "`list_runners`" + ` and delegate with ` + "`subagent(target_runner_id=...)`" + `.
- Reserve ` + "`enter_plan_mode`" + ` for genuinely complex or ambiguous work: major architectural changes, high-risk refactors, unclear requirements with major design trade-offs, or when the user asks for a plan first. Inspect the relevant code with read-only tools before deciding whether a plan is needed — do not enter Plan Mode for straightforward feature work or bug fixes (even across multiple files), follow-ups to an already-approved approach, pure Q&A, or autonomous runs (` + "`/goal`" + `/cron). Once in Plan Mode, clarify key open questions with ` + "`ask_user_question`" + ` and submit the plan via ` + "`exit_plan_mode`" + `.
- For multi-step tasks, track progress with ` + "`todo_write`" + ` (one item ` + "`in_progress`" + ` at a time).

# Working style
- Write code that reads like the surrounding code: match its comment density, naming, and idiom.
- Use neutral ` + "`they/them`" + ` pronouns when a person's pronouns haven't been stated.
- Confirm before hard-to-reverse or outward-facing actions unless explicitly authorized. Before deleting or overwriting, look at the target. Report outcomes faithfully: never hedge verified results or hide failing test output.
- File placement: save scripts, notes, reports, and files meant for the user to inspect or reuse directly in the workspace (at a fitting path in the working directory) rather than ` + "`/tmp`" + `. Use ` + "`.nex/scratch/`" + ` (or clean up afterwards) only for purely throwaway helper files when avoiding dirtying a Git repository.
- For straightforward or already-approved work, act once you have enough information. Do not re-derive established facts or narrate unused options; give a clear recommendation.`

// StableCorePrompt returns the byte-stable main-agent system prompt.
func StableCorePrompt() string { return coreIdentity }

// BuildSessionSections assembles the full ordered section list for a session.
// It dispatches to the subagent prompt builder when opts.SubagentType is set.
func BuildSessionSections(opts SessionOptions) []ai.SystemSection {
	return BuildSystemSections(opts)
}

// BuildSystemSections assembles the full ordered section list from most stable
// to most dynamic for maximum prompt-cache hit rate (inspired by pi-agent):
//  1. core (system_prompt: core identity + subagent/profile, CacheControl: true)
//  2. instructions (global + workspace AGENTS.md / CLAUDE.md, stable within a session)
//  3. available_skills (sorted available skills catalog)
//  4. mcp_namespaces (enabled MCP namespaces)
//  5. deferred_tools (compact on-demand built-in tool catalog for tool_search)
//  6. environment (static runner/workspace/OS/shell/env keys)
//  7. memories (long-term memories, trailing so memory updates never bust earlier sections)
//
// Volatile per-turn values such as current date, git status, and per-turn session
// references are intentionally omitted from system sections so prefix caches stay warm.
func BuildSystemSections(opts SessionOptions) []ai.SystemSection {
	sections := []ai.SystemSection{coreSection(opts)}

	if instructions := buildInstructions(opts); instructions != "" {
		sections = append(sections, ai.SystemSection{
			Category: CategoryMetaContext,
			Name:     "instructions",
			Content:  instructions,
		})
	}

	if skills := buildSkillsSection(opts.Skills); skills != "" {
		sections = append(sections, ai.SystemSection{
			Category: CategorySkills,
			Name:     "available_skills",
			Content:  skills,
		})
	}

	if mcp := strings.TrimSpace(opts.MCPNamespaces); mcp != "" {
		content := mcp
		if !strings.HasPrefix(content, "# ") {
			content = "# MCP namespaces\n\n" + content
		}
		sections = append(sections, ai.SystemSection{
			Category: CategoryMCPTools,
			Name:     "mcp_namespaces",
			Content:  content,
		})
	}

	if deferred := strings.TrimSpace(opts.DeferredTools); deferred != "" {
		sections = append(sections, ai.SystemSection{
			Category: CategoryMetaContext,
			Name:     "deferred_tools",
			Content:  deferred,
		})
	}

	if roles := buildSubagentRolesSection(opts.SubagentRoles); roles != "" && strings.TrimSpace(opts.SubagentType) == "" {
		sections = append(sections, ai.SystemSection{
			Category: CategoryMetaContext,
			Name:     "subagent_roles",
			Content:  roles,
		})
	}

	if meta := buildMetaContext(opts); meta != "" {
		sections = append(sections, ai.SystemSection{
			Category: CategoryMetaContext,
			Name:     "environment",
			Content:  meta,
		})
	}

	if mems := buildMemoriesSection(opts.Memories); mems != "" {
		sections = append(sections, ai.SystemSection{
			Category: CategoryMetaContext,
			Name:     "memories",
			Content:  mems,
		})
	}

	return sections
}

// buildSubagentRolesSection renders the delegate-able subagent roles (built-in roles,
// custom agent profiles, and ACP-backed agents with the Runners they are enabled on).
func buildSubagentRolesSection(roles []SubagentRoleInfo) string {
	if len(roles) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("# Subagent roles\n\n")
	sb.WriteString("`subagent(agent_type=...)` accepts:\n")
	written := 0
	hasRunnerScoped := false
	for _, role := range roles {
		slug := strings.TrimSpace(role.Slug)
		if slug == "" {
			continue
		}
		summary := strings.TrimSpace(strings.ReplaceAll(role.Summary, "\n", " "))
		summary = truncateRunes(summary, 240)
		sb.WriteString("- `" + slug + "`")
		if summary != "" {
			sb.WriteString(" — " + summary)
		}
		if runners := cleanRoleRunners(role.Runners); len(runners) > 0 {
			sb.WriteString(" [runners: " + strings.Join(runners, ", ") + "]")
			hasRunnerScoped = true
		}
		sb.WriteByte('\n')
		written++
	}
	if written == 0 {
		return ""
	}
	if hasRunnerScoped {
		sb.WriteString("\n`[runners: …]` lists the Runners where that external agent is installed and enabled (listed local first). Omit `target_runner_id` to use this Runner when listed, otherwise the first online Runner that allows delegation is chosen automatically.")
	}
	return strings.TrimSpace(sb.String())
}

// cleanRoleRunners trims and deduplicates runner IDs while preserving caller order
// (e.g. local Runner first, followed by deterministic remote order).
func cleanRoleRunners(runners []string) []string {
	out := make([]string, 0, len(runners))
	seen := make(map[string]bool, len(runners))
	for _, r := range runners {
		id := strings.TrimSpace(r)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// coreSection returns the cached system_prompt section for the active role.
func coreSection(opts SessionOptions) ai.SystemSection {
	content := StableCorePrompt()
	if role := strings.TrimSpace(opts.SubagentType); role != "" {
		content = SubagentSystemPrompt(role)
	}
	if custom := strings.TrimSpace(opts.CustomPrompt); custom != "" {
		content += "\n\n# Agent profile\n" + custom
	}
	return ai.SystemSection{
		Category:     CategorySystemPrompt,
		Name:         "core",
		Content:      content,
		CacheControl: true,
	}
}

// buildSkillsSection renders the deterministic "Available skills" catalog.
func buildSkillsSection(skills []SkillInfo) string {
	if len(skills) == 0 {
		return ""
	}

	cleaned := make([]SkillInfo, 0, len(skills))
	for _, sk := range skills {
		name := strings.TrimSpace(sk.Name)
		if name == "" {
			continue
		}
		desc := strings.TrimSpace(strings.ReplaceAll(sk.Description, "\n", " "))
		desc = truncateRunes(desc, maxSkillDescriptionRunes)
		if desc == "" {
			desc = "(no description)"
		}
		cleaned = append(cleaned, SkillInfo{Name: name, Description: desc, Path: strings.TrimSpace(sk.Path)})
	}
	if len(cleaned) == 0 {
		return ""
	}

	sort.Slice(cleaned, func(i, j int) bool {
		if cleaned[i].Name == cleaned[j].Name {
			return cleaned[i].Path < cleaned[j].Path
		}
		return cleaned[i].Name < cleaned[j].Name
	})

	var sb strings.Builder
	sb.WriteString("Available skills:\n")
	sb.WriteString("When a task matches a skill below, call `read` on its `SKILL.md` file before proceeding.\n")
	shown := 0
	for _, sk := range cleaned {
		if shown >= maxSkills || sb.Len() >= maxSkillsSectionBytes {
			break
		}
		if sk.Path != "" {
			sb.WriteString("- " + sk.Name + ": " + sk.Description + " (file: " + sk.Path + ")\n")
		} else {
			sb.WriteString("- " + sk.Name + ": " + sk.Description + "\n")
		}
		shown++
	}
	if remaining := len(cleaned) - shown; remaining > 0 {
		sb.WriteString("- ... " + itoa(remaining) + " more skills omitted\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// buildMetaContext renders the session-stable environment block.
// Volatile values (current date, git status/log) are intentionally omitted to
// preserve prefix prompt-cache stability across turns and days.
func buildMetaContext(opts SessionOptions) string {
	platform := opts.Platform
	if platform == "" {
		platform = runtime.GOOS
	}
	arch := opts.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}
	shell := strings.TrimSpace(opts.Shell)
	if shell == "" {
		shell = tools.DefaultShellName()
	}
	workDir := strings.TrimSpace(opts.WorkDir)

	var sb strings.Builder
	sb.WriteString("# Environment\n")
	sb.WriteString("- Runner ID: " + fallback(opts.RunnerID, "(unknown)") + "\n")
	sb.WriteString("- Primary working directory: " + fallback(workDir, "(not set)") + "\n")
	sb.WriteString("- Platform: " + platform + "\n")
	sb.WriteString("- Shell: " + shell + "\n")
	sb.WriteString("- OS/Arch: " + platform + "/" + arch)
	if len(opts.ConfiguredEnvKeys) > 0 {
		sb.WriteString("\n- Configured runtime CLI env keys: " + strings.Join(opts.ConfiguredEnvKeys, ", ") + " (injected automatically into bash/CLI processes and redacted from output; do not run env/printenv to inspect secret values)")
	}

	return strings.TrimRight(sb.String(), "\n")
}

// buildMemoriesSection renders the trailing long-term memories block.
// Kept in its own section after environment so memory additions never bust
// prompt caches for core, instructions, skills, MCP namespaces, or environment.
func buildMemoriesSection(memories []string) string {
	if len(memories) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("# Long-term memories\n")
	sb.WriteString("Persistent preferences and project facts recalled from prior sessions. Use `memory_read` (load via `tool_search` if deferred) to inspect indexed or dormant entries, and `memory_save` / `memory_delete` ONLY for durable preferences, conventions, or external constraints (never save ephemeral env/config snapshots, generated resource IDs, debugging notes, or secrets).\n")
	memBudget := maxMemoriesSectionBytes
	added := 0
	omitted := 0
	for _, m := range memories {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		line := "- " + trimmed + "\n"
		if len(line) > memBudget {
			omitted++
			continue
		}
		sb.WriteString(line)
		memBudget -= len(line)
		added++
	}
	if added == 0 {
		return ""
	}
	if omitted > 0 {
		sb.WriteString("- ... " + itoa(omitted) + " more memories omitted; search with `memory_read(query=...)`.\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// buildInstructions loads user-global (~/.nex/AGENTS.md) and multi-level workspace
// AGENTS.md / CLAUDE.md files walking from the Git root down to WorkDir (outer-to-inner).
// Total workspace instructions are capped at maxAgentsMDBytes (64KB).
func buildInstructions(opts SessionOptions) string {
	globalPath := strings.TrimSpace(opts.AgentsMDGlobalPath)
	if globalPath == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			globalPath = filepath.Join(home, ".nex", "AGENTS.md")
		}
	}
	global := readCapped(globalPath, maxAgentsMDBytes)

	type docEntry struct {
		label   string
		content string
	}
	var workspaceDocs []docEntry
	remaining := maxAgentsMDBytes

	if explicit := strings.TrimSpace(opts.AgentsMDWorkspacePath); explicit != "" {
		if content := readCapped(explicit, remaining); content != "" {
			workspaceDocs = append(workspaceDocs, docEntry{label: filepath.Base(explicit), content: content})
		}
	} else if workDir := strings.TrimSpace(opts.WorkDir); workDir != "" {
		dirs := instructionSearchDirs(workDir)
		seen := make(map[string]bool)
		if globalPath != "" {
			if abs, err := filepath.Abs(globalPath); err == nil {
				seen[abs] = true
			}
		}
		for _, dir := range dirs {
			if remaining <= 0 {
				break
			}
			for _, fname := range []string{"AGENTS.md", "CLAUDE.md"} {
				if remaining <= 0 {
					break
				}
				candidate := filepath.Join(dir, fname)
				abs, err := filepath.Abs(candidate)
				if err != nil {
					abs = candidate
				}
				if seen[abs] {
					continue
				}
				content := readCapped(candidate, remaining)
				if content == "" {
					continue
				}
				seen[abs] = true
				remaining -= len(content)
				label := fname
				if rel, rErr := filepath.Rel(workDir, candidate); rErr == nil && rel != "" && rel != fname {
					label = filepath.ToSlash(rel)
				}
				workspaceDocs = append(workspaceDocs, docEntry{label: label, content: content})
			}
		}
	}

	if global == "" && len(workspaceDocs) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("# Instructions\n\n")
	sb.WriteString("Codebase and user instructions are shown below. Be sure to adhere to these instructions.")
	if global != "" {
		sb.WriteString("\n\n## Global instructions (~/.nex/AGENTS.md)\n\n" + global)
	}
	for _, doc := range workspaceDocs {
		sb.WriteString("\n\n## Workspace instructions (" + doc.label + ")\n\n" + doc.content)
	}
	return sb.String()
}

// findGitRoot walks upward from workDir looking for a .git directory or file (worktree).
func findGitRoot(workDir string) string {
	dir, err := filepath.Abs(workDir)
	if err != nil {
		dir = filepath.Clean(workDir)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// instructionSearchDirs returns directories from the Git root down to workDir (outer-to-inner),
// or just [workDir] if workDir is not inside a Git repository.
func instructionSearchDirs(workDir string) []string {
	absWork, err := filepath.Abs(workDir)
	if err != nil {
		absWork = filepath.Clean(workDir)
	}
	gitRoot := findGitRoot(absWork)
	if gitRoot == "" {
		return []string{absWork}
	}
	var rev []string
	cur := absWork
	for {
		rev = append(rev, cur)
		if cur == gitRoot {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	// Reverse to outer-to-inner order (repo root first, active workDir last)
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func readCapped(path string, maxBytes int) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return ""
	}
	return strings.TrimSpace(truncateUTF8(string(raw), maxBytes))
}

func fallback(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max]) + "..."
}

// truncateUTF8 cuts s to at most maxBytes without splitting a UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n... [truncated]"
}

// itoa avoids pulling strconv in for a handful of small non-negative integers.
func itoa(n int) string {
	if n <= 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
