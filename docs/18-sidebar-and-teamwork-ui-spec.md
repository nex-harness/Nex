# 18. Sidebar Architecture & Teamwork Drill-Down Spec

> Status: Phase 1 implemented (Icon Rail + Stable In-Place Sessions); Phase 2 planned (Teamwork Drill-Down)

## 1. Goals & Pain Points

1. **Spatial Stability (No Jumping Sessions)**:
   - Previously, running or unread sessions were automatically promoted out of their project group into a top "Active" section, and dropped back into their project group once clicked/read. This broke spatial memory and caused rows to jump around.
   - **Rule**: Sessions always stay in their natural project/recent position. The **Pinned** section is strictly reserved for user-pinned sessions.
2. **Multi-Runner Navigation without Header Clutter**:
   - Horizontal runner filter pills wrap across multiple lines when 4+ runners are connected, consuming vertical space above the task list.
   - **Rule**: Move scope selection (`All`, `Active / Running`, and individual Runners) into a compact Telegram-style **Left Icon Rail** (`~52px` wide) on desktop, with live online dots and per-runner active/unread count badges.
3. **Teamwork (Parent + Subagent Sessions) Scalability**:
   - Deep Obsidian-style multi-level folder trees quickly exhaust horizontal width in a `260–300px` sidebar and flood history with transient worker sessions.
   - **Rule**: Adopt a **Single-Column Drill-Down** pattern inspired by Telegram Forum Topics.

---

## 2. Three-Layer Navigation Architecture

```
+--------+-----------------------------------+--------------------------------+
|  Rail  |         Session List Pane         |          Workspace             |
| (52px) |            (240-300px)            |                                |
+--------+-----------------------------------+--------------------------------+
| [All]  | Task List    [Project|Recent] [Q] |                                |
| [⚡2]  | --------------------------------- |   Conversation / Code / Term   |
| ------ | Pinned (manual only)              |                                |
| [M4]•  |   • Nex开发-Neon                  |                                |
| [Corp] | Projects                          |                                |
| [HK]   |   v Nex-v3  [M4]              [+] |                                |
| [Win]  |     • Fix runner auth       6m    |                                |
|        |     • Memory iteration      2d    |                                |
|        |   > hecate  [Corp]  ●1            |                                |
| [⚙]    |                                   |                                |
+--------+-----------------------------------+--------------------------------+
```

### 2.1 Left Icon Rail
- **Top scopes**:
  - `All` (`all`): shows all sessions across all runners.
  - `Active` (`active`): filters to sessions that are currently `running`, `waiting_approval`, or `unread`, with a live numeric badge when `count > 0`. Clicking it focuses on active work without mutating session positions in `All` or per-runner views.
- **Runner items** (separated by a thin divider, shown when `runnerTabs.length >= 1`):
  - Compact rounded-square tile displaying a 2–4 char short label (e.g., `M4`, `Corp`, `HK`, `Win`) tinted by runner hash (or neutral per `sidebarRunnerStyle`).
  - Bottom-right dot indicating `online` (green) vs `offline` (muted).
  - Top-right pill badge showing the count of active/unread sessions on that runner.
  - Clicking a runner filters the main list to that runner; clicking the active runner again resets to `All`.
- **Bottom utility**:
  - Settings button anchored at the bottom of the rail (freeing footer height in the list pane).

### 2.2 Main Session List (Stable In-Place)
- **Pinned section**: Only sessions explicitly pinned by the user (`pinnedSessionIds`). Never auto-populated.
- **Project / Recent views**:
  - Sessions remain in their project group (or recent time bucket) even while `running`, `waiting_approval`, or `unread`.
  - Collapsed project headers surface a subtle pulsing dot / count indicator when any child session inside is running or unread.
  - When `Active` rail filter is selected, the list displays only active/unread sessions (with runner & project context) so users can triage quickly without losing their place in `All`.

---

## 3. Phase 2: Teamwork Drill-Down (Planned)

When Teamwork (multi-agent parent + child sessions) is enabled:

1. **Collapsed in Main List (Default)**:
   - A Teamwork root session occupies a **single row** in its project group, showing a compact team badge (e.g., `⚡ 3` or `2/4`) indicating active/total subagents.
2. **In-Place Drill-Down View**:
   - Clicking the team badge (or entering a Teamwork session) transitions the **Session List Pane** in-place (keeping the Left Rail intact) to:
     - Header: `< Back` + Teamwork title + member count (`4 agents`).
     - Pinned top rows: `# Main` (the coordinator / root conversation) and a compact `# Tasks (done/total)` / Mailbox summary entry (clicking opens or focuses the Team Tasks & Mailbox view in the right workbench pane).
     - Below: flat list of subagent sessions with role icon, live status dot, agent name, target runner short tag (e.g., `[M4]`, `[Linux]` for cross-runner teams), and last activity time — using the full width of the list pane without nested indentation.
   - Clicking `< Back` returns to the previous rail scope (`All` / `Active` / specific Runner) at the exact prior scroll position.
3. **Cross-Runner Attribution & Badge Accounting**:
   - **Runner scope ownership**: A cross-runner Teamwork session belongs to its **root session's runner** in the main list so it never duplicates across multiple runner tabs; individual member rows display their actual target runner badge inside the drill-down view.
   - **Active badge counting**: The Left Rail `Active` badge counts **top-level sessions** (a running Teamwork root session counts as `1`, regardless of how many subagents are active inside), while the row's own `active/total` team badge communicates internal concurrency.
4. **Responsive & New-Task Alignment**:
   - On narrow/mobile viewports, the Left Rail collapses into a compact horizontal scope bar or drawer header while keeping the same scope semantics.
   - Creating a new task while a specific Runner scope is active in the Left Rail automatically defaults both the target runner and its `workspace_default` path.
