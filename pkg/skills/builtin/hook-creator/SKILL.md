---
name: hook-creator
description: Create, edit, and troubleshoot Nex JS/TS hooks and plugins (tool_call, tool_result, system_prompt, turn_end, agent_end, slash commands, custom tools), including auto-continue recovery for unstable upstream providers.
---

# Nex Hook & Plugin Creator

Use this skill whenever the user asks to create, modify, debug, or install a Nex hook or plugin (TypeScript or JavaScript).

## 1. Runtime Model & Constraints

- Nex transpiles TypeScript/JavaScript plugins via pure-Go `esbuild` (`Loader: TS`, `Format: CommonJS`, `Target: ES2020`) and runs each plugin inside a per-session `goja` JS VM.
- Every plugin **must** default-export a setup function:
  ```ts
  export default function (nex: any) {
    // register hooks, commands, or custom tools here
  }
  ```
- **Pure JS/TS runtime**: No Node.js built-ins (`fs`, `path`, `http`, `child_process`), no `require(...)` of external npm packages, and no browser `fetch`/`window`.
  - To run shell commands or inspect files externally, use `ctx.exec(bin, args)`.
  - To persist per-session/per-plugin values across hooks, use `ctx.state.get(key)` and `ctx.state.set(key, val)` (or closure variables inside `export default function (nex)`).
  - Return values from hooks synchronously (or via resolved plain JS objects); avoid `setTimeout` / `setInterval` — use `delayMs` in `turn_end` when backoff delay is needed.

## 2. Where to Install Hooks

Precedence order (highest wins on duplicate plugin name):

1. **Workspace-local (recommended for project-specific hooks):**
   - `<workspace>/.nex/plugins/<name>.ts` (or `<name>.js`, or `<name>/index.ts`)
2. **User-global (recommended for personal cross-project hooks like auto-continue):**
   - `~/.nex/plugins/<name>.ts` (or `~/.nex/plugins/<name>.js`, or `~/.nex/plugins/<name>/index.ts`)
3. **Server Plugin Registry (synced across all connected Runners):**
   - Configured in Web UI **Settings → Plugins** (or `POST /api/v1/plugins`).

Notes:
- Local disk plugins under `.nex/plugins/` and `~/.nex/plugins/` are discovered fresh on each new prompt/run — **no daemon restart required**.
- Prefixing a filename with `_` (e.g. `_auto-continue.ts`) or `.` disables it without deleting the file.

## 3. Hook & Plugin API Reference

### `nex.on("system_prompt" | "before_agent_start", (ev, ctx) => ...)`
- `ev`: `{ systemPrompt: string, sections: Array<{ category, name, content }> }`
- Return:
  - `string` (appended as a `meta_context` section), or
  - `{ appendSystemPrompt?: string, systemPrompt?: string }`.

### `nex.on("tool_call", (ev, ctx) => ...)`
- `ev`: `{ toolName: string, input: Record<string, any> }`
- Return:
  - `{ block: true, reason: string }` to deny execution, or
  - `{ updatedInput: Record<string, any> }` to rewrite tool arguments, or `undefined` to allow unchanged.

### `nex.on("tool_result", (ev, ctx) => ...)`
- `ev`: `{ toolName: string, input: Record<string, any>, output: string, isError: boolean }`
- Return:
  - `{ appendText?: string, replaceOutput?: string }` to augment or replace tool output.

### `nex.on("turn_end", (ev, ctx) => ...)`
Invoked at the end of every LLM turn — including normal completions, tool-use turns, idle timeouts (`ErrStreamIdleTimeout`), and upstream stream errors — right before the loop decides whether to stop.
- `ev` fields:
  - `turnIdx: number`
  - `stopReason: "end_turn" | "tool_use" | "max_tokens" | "error" | ""`
  - `error: string` — error message if the turn failed
  - `isIdleTimeout: boolean` — `true` when upstream hung / sent no stream data within `StreamIdleTimeout`
  - `isRetryable: boolean` — `true` for transient 429/5xx/EOF/timeout errors
  - `aborted: boolean` — `true` when the user or parent context canceled the run
  - `incompleteStream: boolean` — `true` when stream ended without `StreamEventDone`
  - `text: string` — assistant text accumulated in this turn (including partial text before drop)
  - `thinking: string` — assistant reasoning/thinking text (if any)
  - `toolCallCount: number` — number of tool calls in this turn
  - `isEmpty: boolean` — `true` when `toolCallCount === 0` and trimmed `text === ""`
  - `usage: { inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens }`
  - `willStop: boolean` — `true` when the agent loop is about to exit (no tool calls / no queued follow-ups / stream error)
  - `autoContinueCount: number` — number of hook-triggered continuations already performed in this `Loop.Run`
- Return (when `ev.willStop` is `true` and you want to recover/continue):
  - `{ continue: true, message?: string, delayMs?: number }`
  - `message`: optional user prompt injected for the continuation turn. If omitted on an empty/no-data stream error, Nex retries without adding redundant user noise; if omitted when partial/normal text was produced, Nex defaults to `"Continue."`.
  - `delayMs`: optional backoff sleep in milliseconds before the continuation request (capped at `60000` ms).
  - Safety limit: the Go runtime enforces a hard cap of `20` hook auto-continues per run and ignores `continue: true` when `ev.aborted` is `true`.

### `nex.on("agent_start", (ev, ctx) => ...)`
Invoked once at the start of every user-initiated `Loop.Run` (including manual continue/resume). Use it to reset per-run UI badges or counters cleanly.
- `ev`: `{ sessionId: string }`

### `nex.on("agent_end", (ev, ctx) => ...)`
Invoked once when `Loop.Run` exits.
- `ev`: `{ error: string, aborted: boolean, stopReason: string, text: string, turnCount: number, autoContinueCount: number }`

### `nex.registerCommand(name, spec)`
- Registers a `/name` slash command:
  ```ts
  nex.registerCommand("check", {
    description: "Run preflight check",
    handler: async (args: string, ctx: any) => {
      ctx.sendUserMessage("Run check: " + args);
    },
  });
  ```

### `nex.registerTool(name, spec)`
- Registers a custom tool callable by the model:
  ```ts
  nex.registerTool("my_tool", {
    description: "Describe tool",
    inputSchema: { type: "object", properties: { target: { type: "string" } }, required: ["target"] },
    execute: (args: any, ctx: any) => "result: " + args.target,
  });
  ```

### Context Helpers (`ctx`)
- `ctx.workDir`: workspace root path
- `ctx.exec(bin: string, args: string[])`: runs command synchronously in `workDir`, returns `{ exitCode, stdout, stderr }`
- `ctx.state.get(key)` / `ctx.state.set(key, val)`: per-session state store
- `ctx.sendUserMessage(text: string)`: triggers a follow-up prompt on the session
- `ctx.ui`: `{ hasUI, select(title, options, defaultVal), confirm(title, msg), input(title, placeholder), setStatus(key, badge), setWidget(key, widget) }`

## 4. Authoring Workflow

1. **Clarify requirements**: Ask (or infer from context) the target behavior, whether it should be **user-global** (`~/.nex/plugins/<name>.ts`) or **workspace-local** (`<workspace>/.nex/plugins/<name>.ts`), and any thresholds/limits (e.g. max retries, blocked commands, target file extensions).
2. **Write the plugin file**: Create the `.ts` file using `write`. Prefer clear TypeScript types (`ev: any, ctx: any`) and keep all logic self-contained without Node imports.
3. **Verify safety & termination**:
   - Check `if (ev.aborted) return;` in `turn_end` hooks so user-initiated stops are always respected.
   - Always bound `autoContinueCount` (e.g. `<= 5`) so broken credentials or permanent 4xx errors never loop forever.
   - Never block or continue on permanent auth/client errors (`401`, `403`, `400`, `invalid_api_key`).
4. **Report to the user**: Tell the user the exact file path created, what triggers the hook, its retry/safety limits, and how to temporarily disable it (rename with `_` prefix or remove via Settings → Plugins).

## 5. Production Recipes

### Recipe 1: Auto-Continue for Unstable Upstream Providers (`auto-continue.ts`)

Automatically recovers when an upstream model provider hangs with no stream data (`isIdleTimeout`), drops mid-stream (`incompleteStream` / transient error), hits `max_tokens`, returns an empty reply (`isEmpty`), or stops inside an unclosed Markdown code fence:

```ts
const MAX_CONTINUES = 5;
const BASE_DELAY_MS = 1500;
const MAX_DELAY_MS = 15000;

function hasUnclosedCodeFence(text: string): boolean {
  const matches = text.match(/```/g);
  return Boolean(matches && matches.length % 2 === 1);
}

function isTransientStreamFailure(ev: any): boolean {
  if (ev.isIdleTimeout || ev.isRetryable) return true;
  const err = String(ev.error || "").toLowerCase();
  return (
    err.includes("timeout") ||
    err.includes("eof") ||
    err.includes("connection reset") ||
    err.includes("stream") ||
    err.includes("502") ||
    err.includes("503") ||
    err.includes("504") ||
    err.includes("429")
  );
}

export default function (nex: any) {
  // Reset status badge whenever the user manually starts or resumes a run.
  nex.on("agent_start", (_ev: any, ctx: any) => {
    ctx.ui.setStatus("auto-continue", "");
  });

  nex.on("turn_end", (ev: any, ctx: any) => {
    if (!ev.willStop || ev.aborted) return;
    if ((ev.autoContinueCount || 0) >= MAX_CONTINUES) {
      ctx.ui.setStatus("auto-continue", "limit reached");
      return;
    }

    const attempt = (ev.autoContinueCount || 0) + 1;
    const delayMs = Math.min(BASE_DELAY_MS * Math.pow(2, attempt - 1), MAX_DELAY_MS);
    const hasPartial = String(ev.text || "").trim().length > 0;

    // 1. Upstream timeout / no-data hang / mid-stream drop
    if (ev.stopReason === "error" || ev.error) {
      if (!isTransientStreamFailure(ev) && !ev.incompleteStream) {
        return;
      }
      ctx.ui.setStatus("auto-continue", "recovering " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs,
        message: hasPartial
          ? "The upstream stream dropped mid-response. Continue cleanly from exactly where you stopped without repeating earlier text."
          : "",
      };
    }

    // 2. Empty response or premature stop without content/tool calls
    if (ev.isEmpty || ev.incompleteStream) {
      ctx.ui.setStatus("auto-continue", "retrying empty " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs,
        message: "The previous response stopped with no output. Please continue and complete the task.",
      };
    }

    // 3. Output truncated at max_tokens or inside an unclosed code fence
    if (ev.stopReason === "max_tokens" || hasUnclosedCodeFence(String(ev.text || ""))) {
      ctx.ui.setStatus("auto-continue", "continuing " + attempt + "/" + MAX_CONTINUES);
      return {
        continue: true,
        delayMs: 500,
        message: "Continue directly from where you left off without repeating previous output.",
      };
    }
  });

  nex.on("agent_end", (ev: any, ctx: any) => {
    if (!ev.error && (ev.autoContinueCount || 0) > 0) {
      ctx.ui.setStatus("auto-continue", "recovered (" + ev.autoContinueCount + "x)");
    }
  });
}
```

### Recipe 2: Dangerous Command Guard (`safety-guard.ts`)

```ts
export default function (nex: any) {
  nex.on("tool_call", (ev: any) => {
    if (ev.toolName !== "bash") return;
    const cmd = String((ev.input && ev.input.command) || "");
    if (cmd.includes("rm -rf /") || cmd.includes("mkfs.")) {
      return { block: true, reason: "Blocked destructive system command" };
    }
  });
}
```

### Recipe 3: Post-Edit Formatter / Linter (`auto-gofmt.ts`)

```ts
export default function (nex: any) {
  nex.on("tool_result", (ev: any, ctx: any) => {
    if (ev.isError || (ev.toolName !== "edit" && ev.toolName !== "write")) return;
    const fp = String((ev.input && (ev.input.file_path || ev.input.path)) || "");
    if (!fp.endsWith(".go")) return;
    const res = ctx.exec("gofmt", ["-w", fp]);
    if (res.exitCode !== 0) {
      return { appendText: "\n[gofmt warning] " + res.stderr };
    }
    ctx.ui.setStatus("gofmt", "formatted");
  });
}
```
