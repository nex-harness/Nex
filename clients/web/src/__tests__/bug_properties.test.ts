import { render } from '@testing-library/react';
import { createElement } from 'react';
import { describe, expect, it, vi } from 'vitest';
import {
  clampEffortIndex,
  formatEffortLabel,
  resolveEffortLevels,
} from '../core/effort';
import { checkPasswordPolicy, isStrongPassword, MIN_STRONG_PASSWORD_LENGTH } from '../core/passwordPolicy';
import {
  applySessionEvent,
  applySessionEvents,
  emptyStreamState,
  RawSessionEventRow,
  sealRunningItems,
  SessionStreamState,
} from '../core/reducer';
import { buildTurnTimeline, partitionTurnTimeline } from '@nex/shared/core/turnTimeline';
import { MarkdownRenderer } from '../features/MarkdownRenderer';
import type { ChatTurnItem, ToolCallCard } from '../core/types';

// Deterministic Mulberry32 PRNG so every property test is 100% reproducible.
function makeRng(seed: number) {
  let a = seed >>> 0;
  return () => {
    a |= 0;
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

function generateRandomEventStream(rng: () => number, count: number): RawSessionEventRow[] {
  const events: RawSessionEventRow[] = [];
  let seq = 1;
  let turnIdx = 0;
  let activeCalls: string[] = [];
  let callCounter = 0;
  const baseTs = 1700000000000;

  for (let i = 0; i < count; i++) {
    const ts = rng() < 0.3 ? Math.floor((baseTs + i * 1000) / 1000) : baseTs + i * 100;
    const roll = rng();
    // Occasionally emit duplicate or out-of-order seqs to test monotonicity guard
    const evSeq = rng() < 0.08 && seq > 2 ? seq - 1 : seq++;

    if (i === 0 || roll < 0.06) {
      events.push({ session_id: 's_prop', seq: evSeq, turn_idx: turnIdx, event_type: 'agent_start', payload: {}, created_at: ts });
    } else if (roll < 0.14) {
      events.push({
        session_id: 's_prop',
        seq: evSeq,
        turn_idx: ++turnIdx,
        event_type: 'message_end',
        payload: { message: { role: 'user', content: [{ type: 'text', text: `prompt ${i}` }] } },
        created_at: ts,
      });
    } else if (roll < 0.22) {
      events.push({ session_id: 's_prop', seq: evSeq, turn_idx: turnIdx, event_type: 'message_start', payload: {}, created_at: ts });
    } else if (roll < 0.45) {
      const kind = rng() < 0.5 ? 'thinking' : 'text';
      events.push({
        session_id: 's_prop',
        seq: evSeq,
        turn_idx: turnIdx,
        event_type: 'message_update',
        payload: { delta_kind: kind, delta: `chunk_${i} ` },
        created_at: ts,
      });
    } else if (roll < 0.65) {
      const cid = `c_${++callCounter}`;
      activeCalls.push(cid);
      const blocks: Array<Record<string, unknown>> = [];
      if (rng() < 0.6) blocks.push({ type: 'thinking', thinking: `think ${i}` });
      if (rng() < 0.7) blocks.push({ type: 'text', text: `prose ${i}` });
      blocks.push({ type: 'tool_call', tool_call_id: cid, tool_name: rng() < 0.5 ? 'read' : 'bash', arguments: '{"path":"a.go"}' });
      events.push({
        session_id: 's_prop',
        seq: evSeq,
        turn_idx: turnIdx,
        event_type: 'message_end',
        payload: { message: { role: 'assistant', content: blocks } },
        created_at: ts,
      });
    } else if (roll < 0.75 && activeCalls.length > 0) {
      const cid = activeCalls[Math.floor(rng() * activeCalls.length)];
      events.push({
        session_id: 's_prop',
        seq: evSeq,
        turn_idx: turnIdx,
        event_type: 'tool_execution_start',
        payload: { tool_call_id: cid, tool_name: 'read' },
        created_at: ts,
      });
    } else if (roll < 0.85 && activeCalls.length > 0) {
      const cid = activeCalls[Math.floor(rng() * activeCalls.length)];
      events.push({
        session_id: 's_prop',
        seq: evSeq,
        turn_idx: turnIdx,
        event_type: 'tool_execution_update',
        payload: { tool_call_id: cid, delta: `out_${i}\n` },
        created_at: ts,
      });
    } else if (roll < 0.93 && activeCalls.length > 0) {
      const idx = Math.floor(rng() * activeCalls.length);
      const cid = activeCalls[idx];
      activeCalls.splice(idx, 1);
      events.push({
        session_id: 's_prop',
        seq: evSeq,
        turn_idx: turnIdx,
        event_type: 'tool_execution_end',
        payload: { tool_call_id: cid, tool_name: 'read', tool_result: { output: `done_${i}`, is_error: rng() < 0.2 } },
        created_at: ts,
      });
    } else if (roll < 0.96) {
      events.push({
        session_id: 's_prop',
        seq: evSeq,
        turn_idx: turnIdx,
        event_type: 'workflow_step',
        payload: {
          workflow_step: {
            workflow_name: 'wf',
            step_id: `st_${i % 3}`,
            step_name: `Step ${i % 3}`,
            status: rng() < 0.5 ? 'running' : 'completed',
          },
        },
        created_at: ts,
      });
    } else {
      events.push({
        session_id: 's_prop',
        seq: evSeq,
        turn_idx: turnIdx,
        event_type: 'agent_end',
        payload: {},
        created_at: ts,
      });
    }
  }
  return events;
}

describe('Property Tests & Formal Invariant Proofs (Web/Shared)', () => {
  it('Invariant I8: applySessionEvents is 100% observationally equivalent to incremental applySessionEvent and associative under splits', () => {
    vi.useFakeTimers();
    vi.setSystemTime(1700005000000);
    try {
      const rng = makeRng(20261208);
      for (let trial = 0; trial < 80; trial++) {
        const evs = generateRandomEventStream(rng, 25 + Math.floor(rng() * 60));
        const splitAt = Math.floor(rng() * evs.length);

        let inc: SessionStreamState = emptyStreamState();
        for (const ev of evs) {
          inc = applySessionEvent(inc, 'run_prop', ev);
        }

        const batchAll = applySessionEvents(emptyStreamState(), 'run_prop', evs);
        const batchSplit = applySessionEvents(
          applySessionEvents(emptyStreamState(), 'run_prop', evs.slice(0, splitAt)),
          'run_prop',
          evs.slice(splitAt),
        );

        expect(batchAll).toEqual(inc);
        expect(batchSplit).toEqual(inc);
      }
    } finally {
      vi.useRealTimers();
    }
  });

  it('Invariant I1 (Counterexample Fixed): applySessionEvent and applySessionEvents preserve orthogonal fields (workflowSteps, firstSeq, hasMoreHistory, loadingOlderHistory)', () => {
    const init: SessionStreamState = {
      ...emptyStreamState(),
      firstSeq: 42,
      hasMoreHistory: true,
      loadingOlderHistory: true,
    };
    const afterWf = applySessionEvent(init, 'run_1', {
      session_id: 's1',
      seq: 50,
      turn_idx: 1,
      event_type: 'workflow_step',
      payload: {
        workflow_step: { workflow_name: 'deploy', step_id: 'build', step_name: 'Build', status: 'running' },
      },
      created_at: 1700000000000,
    });
    expect(afterWf.workflowSteps).toHaveLength(1);

    const afterText = applySessionEvent(afterWf, 'run_1', {
      session_id: 's1',
      seq: 51,
      turn_idx: 1,
      event_type: 'message_update',
      payload: { delta_kind: 'text', delta: 'Building...' },
      created_at: 1700000001000,
    });
    expect(afterText.workflowSteps).toHaveLength(1);
    expect(afterText.firstSeq).toBe(42);
    expect(afterText.hasMoreHistory).toBe(true);
    expect(afterText.loadingOlderHistory).toBe(true);

    const afterBatch = applySessionEvents(afterWf, 'run_1', [
      {
        session_id: 's1',
        seq: 51,
        turn_idx: 1,
        event_type: 'message_update',
        payload: { delta_kind: 'text', delta: 'Building...' },
        created_at: 1700000001000,
      },
      {
        session_id: 's1',
        seq: 52,
        turn_idx: 1,
        event_type: 'agent_end',
        payload: {},
        created_at: 1700000002000,
      },
    ]);
    expect(afterBatch.workflowSteps).toHaveLength(1);
    expect(afterBatch.firstSeq).toBe(42);
    expect(afterBatch.hasMoreHistory).toBe(true);
    expect(afterBatch.loadingOlderHistory).toBe(true);
  });

  it('Property (5b8747f, 7e86a01): duplicate seq/message_end events are idempotent and timestamps normalize cleanly to ms', () => {
    const base: RawSessionEventRow = {
      session_id: 's_dup',
      seq: 10,
      turn_idx: 1,
      event_type: 'message_end',
      payload: { message: { role: 'assistant', content: [{ type: 'text', text: 'Final answer' }] } },
      created_at: 1700000050, // seconds!
    };
    const once = applySessionEvent(emptyStreamState(), 'r1', base);
    const twice = applySessionEvent(once, 'r1', base);
    expect(twice).toBe(once);
    expect(once.items).toHaveLength(1);

    const started = applySessionEvent(emptyStreamState(), 'r1', {
      session_id: 's_dup',
      seq: 1,
      turn_idx: 1,
      event_type: 'agent_start',
      payload: {},
      created_at: 1700000050, // seconds -> normalized to ms >= 1e12
    });
    expect(started.runStartedAt).toBe(1700000050 * 1000);
  });

  it('Invariant I9 (f7129a0): sealRunningItems eliminates all streaming, optimistic, compacting, and running tool states', () => {
    const rng = makeRng(777);
    for (let trial = 0; trial < 100; trial++) {
      const count = 1 + Math.floor(rng() * 15);
      const items: ChatTurnItem[] = [];
      for (let i = 0; i < count; i++) {
        const tools: ToolCallCard[] = [];
        const tCount = Math.floor(rng() * 4);
        for (let j = 0; j < tCount; j++) {
          tools.push({
            id: `tc_${i}_${j}`,
            name: 'bash',
            argsText: '{}',
            status: rng() < 0.5 ? 'running' : 'completed',
            streamOutput: 'out',
          });
        }
        items.push({
          id: `it_${i}`,
          role: rng() < 0.3 ? 'compaction' : 'assistant',
          text: 'hi',
          thinking: 'hmm',
          toolCalls: tools,
          streaming: rng() < 0.5,
          optimistic: rng() < 0.5,
          parts: [
            { id: `p1_${i}`, kind: 'thinking', text: 't', streaming: rng() < 0.5 },
            { id: `p2_${i}`, kind: 'text', text: 'x', streaming: rng() < 0.5 },
          ],
          ...(rng() < 0.3
            ? { compaction: { status: rng() < 0.5 ? 'compacting' : 'completed', reason: 'auto' } }
            : {}),
        });
      }
      const sealed = sealRunningItems(items);
      for (const it of sealed) {
        expect(Boolean(it.streaming)).toBe(false);
        expect(Boolean(it.optimistic)).toBe(false);
        expect(it.compaction?.status === 'compacting').toBe(false);
        for (const tc of it.toolCalls) {
          expect(tc.status === 'running').toBe(false);
        }
        for (const pt of it.parts || []) {
          if (pt.kind === 'thinking' || pt.kind === 'text') {
            expect(Boolean(pt.streaming)).toBe(false);
          }
        }
      }
    }
  });

  it('Invariant I10 (c5ef5e5, 048fc68, 5ce7744): buildTurnTimeline + partitionTurnTimeline conserve every tool call exactly once', () => {
    const rng = makeRng(888);
    const toolPool = ['read', 'grep', 'glob', 'browser', 'bash', 'edit', 'write'];
    for (let trial = 0; trial < 100; trial++) {
      const toolCalls: ToolCallCard[] = [];
      const parts: ChatTurnItem['parts'] = [];
      const steps = 1 + Math.floor(rng() * 18);
      for (let s = 0; s < steps; s++) {
        if (rng() < 0.3) {
          parts.push({ id: `th_${s}`, kind: 'thinking', text: `thought ${s}`, streaming: false });
        }
        if (rng() < 0.4) {
          parts.push({ id: `tx_${s}`, kind: 'text', text: `prose ${s}`, streaming: false });
        }
        const cid = `call_${trial}_${s}`;
        const name = toolPool[Math.floor(rng() * toolPool.length)];
        toolCalls.push({
          id: cid,
          name,
          argsText: '{"path":"src/app.ts"}',
          status: rng() < 0.15 ? 'error' : 'completed',
          streamOutput: '',
          finalOutput: 'ok',
        });
        parts.push({ id: `tl_${cid}`, kind: 'tool', toolCallId: cid });
      }
      const item: ChatTurnItem = {
        id: `ast_${trial}`,
        role: 'assistant',
        text: 'final',
        thinking: 'thought',
        toolCalls,
        parts,
        streaming: false,
      };
      const nodes = buildTurnTimeline(item);
      const seenIds: string[] = [];
      for (const n of nodes) {
        if (n.kind === 'tool') seenIds.push(n.tool.id);
        else if (n.kind === 'explore_group' || n.kind === 'browser_group') {
          for (const t of n.tools) seenIds.push(t.id);
        }
      }
      expect(seenIds.sort()).toEqual(toolCalls.map((t) => t.id).sort());

      const part = partitionTurnTimeline(nodes);
      expect(part.processNodes.length + part.finalNodes.length).toBe(nodes.length);
      expect(part.summary.toolCount).toBe(toolCalls.length);
    }
  });

  it('Invariant I11 (b2fe440): MarkdownRenderer terminates without hanging or throwing on adversarial partial headings & random markdown', () => {
    const rng = makeRng(999);
    const fragments = ['#', '##', '###', '#####', '######', '```', '```ts\n', '- ', '1. ', '> ', '| a | b |\n| ---', '**bold', '*em', '[link](u', '\n', 'text '];
    for (let trial = 0; trial < 60; trial++) {
      let md = '';
      const len = 1 + Math.floor(rng() * 15);
      for (let i = 0; i < len; i++) {
        md += fragments[Math.floor(rng() * fragments.length)];
      }
      const { unmount } = render(createElement(MarkdownRenderer, { content: md, streaming: trial % 2 === 0 }));
      unmount();
    }
  });

  it('Properties (effort.ts & passwordPolicy.ts): level clamping & password policy rules hold across generated inputs', () => {
    const rng = makeRng(31415);
    const levels = resolveEffortLevels({
      id: 'deepseek-v4',
      provider_id: 'deepseek',
      display_name: 'DeepSeek V4',
      source: 'custom',
      context_window: 128000,
      max_output_tokens: 8192,
      supports_vision: false,
      supports_pdf: false,
      supports_tools: true,
      supports_reasoning: true,
      supports_caching: true,
      pricing: { input_per_1m: 0, output_per_1m: 0, cache_read_per_1m: 0, cache_write_per_1m: 0 },
      reasoning_levels: ['low', 'high', 'max'],
    });
    expect(levels.map((l) => l.value)).toEqual(['low', 'high', 'max']);
    for (const req of ['', 'off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'unknown']) {
      const idx = clampEffortIndex(levels, req);
      expect(idx).toBeGreaterThanOrEqual(0);
      expect(idx).toBeLessThan(levels.length);
      expect(formatEffortLabel(levels[idx], 'en-US').length).toBeGreaterThan(0);
    }

    const alpha = 'abcdefABCDEF012345!@#';
    for (let trial = 0; trial < 100; trial++) {
      const len = Math.floor(rng() * 32);
      let pw = '';
      for (let i = 0; i < len; i++) pw += alpha[Math.floor(rng() * alpha.length)];
      const checks = checkPasswordPolicy(pw);
      const ok = isStrongPassword(pw);
      expect(checks.length).toBe(Array.from(pw).length >= MIN_STRONG_PASSWORD_LENGTH);
      expect(ok).toBe(checks.length && checks.upper && checks.lower && checks.digit && checks.special);
    }
  });

  it('Regression: applySessionEvents preserves prior items across microcompact compactions while inserting cards for manual/auto compactions', () => {
    const events: RawSessionEventRow[] = [
      {
        session_id: 's_micro',
        seq: 1,
        turn_idx: 0,
        event_type: 'message_end',
        payload: { message: { role: 'user', content: [{ type: 'text', text: 'First question' }] } },
        created_at: 1700000001000,
      },
      {
        session_id: 's_micro',
        seq: 2,
        turn_idx: 0,
        event_type: 'message_end',
        payload: { message: { role: 'assistant', content: [{ type: 'text', text: 'First answer' }] } },
        created_at: 1700000002000,
      },
      {
        session_id: 's_micro',
        seq: 3,
        turn_idx: 0,
        event_type: 'compaction',
        payload: {
          reason: 'microcompact',
          compaction: { status: 'completed', before_messages: 10, after_messages: 10, before_tokens: 90000, after_tokens: 75000 },
        },
        created_at: 1700000003000,
      },
      {
        session_id: 's_micro',
        seq: 4,
        turn_idx: 1,
        event_type: 'message_end',
        payload: { message: { role: 'user', content: [{ type: 'text', text: 'Second question' }] } },
        created_at: 1700000004000,
      },
      {
        session_id: 's_micro',
        seq: 5,
        turn_idx: 1,
        event_type: 'compaction',
        payload: {
          reason: 'manual',
          compaction: { status: 'completed', before_messages: 12, after_messages: 4, before_tokens: 78000, after_tokens: 12000, summary: 'Compacted summary' },
        },
        created_at: 1700000005000,
      },
      {
        session_id: 's_micro',
        seq: 6,
        turn_idx: 2,
        event_type: 'message_end',
        payload: { message: { role: 'assistant', content: [{ type: 'text', text: 'Third answer' }] } },
        created_at: 1700000006000,
      },
    ];

    const batched = applySessionEvents(emptyStreamState(), 'r1', events);
    const sequential = events.reduce((s, ev) => applySessionEvent(s, 'r1', ev), emptyStreamState());

    expect(batched).toEqual(sequential);
    expect(batched.items.map((it) => [it.role, it.text])).toEqual([
      ['user', 'First question'],
      ['assistant', 'First answer'],
      ['user', 'Second question'],
      ['compaction', ''],
      ['assistant', 'Third answer'],
    ]);
    expect(batched.items[3]?.compaction?.reason).toBe('manual');
  });
});
