import { bench, describe } from 'vitest';
import { applySessionEvent, applySessionEvents, emptyStreamState, RawSessionEventRow } from '../core/reducer';

function generateRealisticEvents(turns: number, deltasPerTurn: number): RawSessionEventRow[] {
  const events: RawSessionEventRow[] = [];
  let seq = 1;
  const baseTs = 1700000000000;
  for (let t = 0; t < turns; t++) {
    events.push({
      session_id: 'sess_bench',
      seq: seq++,
      turn_idx: t,
      event_type: 'agent_start',
      payload: {},
      created_at: baseTs + t * 10000,
    });
    events.push({
      session_id: 'sess_bench',
      seq: seq++,
      turn_idx: t,
      event_type: 'message_end',
      payload: { message: { role: 'user', content: [{ type: 'text', text: `User prompt ${t}` }] } },
      created_at: baseTs + t * 10000 + 1,
    });
    events.push({
      session_id: 'sess_bench',
      seq: seq++,
      turn_idx: t,
      event_type: 'message_start',
      payload: {},
      created_at: baseTs + t * 10000 + 2,
    });
    for (let d = 0; d < deltasPerTurn; d++) {
      events.push({
        session_id: 'sess_bench',
        seq: seq++,
        turn_idx: t,
        event_type: 'message_update',
        payload: { delta_kind: 'thinking', delta: `thought chunk ${d} ` },
        created_at: baseTs + t * 10000 + 10 + d,
      });
    }
    for (let d = 0; d < deltasPerTurn; d++) {
      events.push({
        session_id: 'sess_bench',
        seq: seq++,
        turn_idx: t,
        event_type: 'message_update',
        payload: { delta_kind: 'text', delta: `answer chunk ${d} ` },
        created_at: baseTs + t * 10000 + 100 + d,
      });
    }
    const callId = `call_${t}`;
    events.push({
      session_id: 'sess_bench',
      seq: seq++,
      turn_idx: t,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            { type: 'thinking', thinking: 'thought summary' },
            { type: 'text', text: 'calling tool' },
            { type: 'tool_call', tool_call_id: callId, tool_name: 'read_file', arguments: '{"path":"a.go"}' },
          ],
        },
      },
      created_at: baseTs + t * 10000 + 500,
    });
    events.push({
      session_id: 'sess_bench',
      seq: seq++,
      turn_idx: t,
      event_type: 'tool_execution_start',
      payload: { tool_call_id: callId, tool_name: 'read_file' },
      created_at: baseTs + t * 10000 + 510,
    });
    for (let d = 0; d < 10; d++) {
      events.push({
        session_id: 'sess_bench',
        seq: seq++,
        turn_idx: t,
        event_type: 'tool_execution_update',
        payload: { tool_call_id: callId, delta: `line ${d}\n` },
        created_at: baseTs + t * 10000 + 520 + d,
      });
    }
    events.push({
      session_id: 'sess_bench',
      seq: seq++,
      turn_idx: t,
      event_type: 'tool_execution_end',
      payload: { tool_call_id: callId, tool_name: 'read_file', tool_result: { output: 'ok', is_error: false } },
      created_at: baseTs + t * 10000 + 600,
    });
    events.push({
      session_id: 'sess_bench',
      seq: seq++,
      turn_idx: t,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [{ type: 'text', text: `Final response for turn ${t}` }],
        },
      },
      created_at: baseTs + t * 10000 + 700,
    });
    events.push({
      session_id: 'sess_bench',
      seq: seq++,
      turn_idx: t,
      event_type: 'agent_end',
      payload: {},
      created_at: baseTs + t * 10000 + 800,
    });
  }
  return events;
}

const sample4000 = generateRealisticEvents(40, 40); // ~3,960 events across 40 turns

function generateLongSingleTurnEvents(toolCount: number, deltasPerCall: number): RawSessionEventRow[] {
  const events: RawSessionEventRow[] = [];
  let seq = 1;
  const baseTs = 1700000000000;
  events.push({ session_id: 's', seq: seq++, turn_idx: 0, event_type: 'agent_start', payload: {}, created_at: baseTs });
  events.push({
    session_id: 's',
    seq: seq++,
    turn_idx: 0,
    event_type: 'message_end',
    payload: { message: { role: 'user', content: [{ type: 'text', text: 'Go' }] } },
    created_at: baseTs + 1,
  });
  for (let i = 0; i < toolCount; i++) {
    const cid = `tc_${i}`;
    events.push({
      session_id: 's',
      seq: seq++,
      turn_idx: 0,
      event_type: 'message_start',
      payload: {},
      created_at: baseTs + 10 + i * 100,
    });
    for (let d = 0; d < deltasPerCall; d++) {
      events.push({
        session_id: 's',
        seq: seq++,
        turn_idx: 0,
        event_type: 'message_update',
        payload: { delta_kind: 'text', delta: `step ${i} chunk ${d} ` },
        created_at: baseTs + 11 + i * 100 + d,
      });
    }
    events.push({
      session_id: 's',
      seq: seq++,
      turn_idx: 0,
      event_type: 'message_end',
      payload: {
        message: {
          role: 'assistant',
          content: [
            { type: 'text', text: `step ${i}` },
            { type: 'tool_call', tool_call_id: cid, tool_name: 'read', arguments: '{"path":"a.go"}' },
          ],
        },
      },
      created_at: baseTs + 50 + i * 100,
    });
    events.push({
      session_id: 's',
      seq: seq++,
      turn_idx: 0,
      event_type: 'tool_execution_start',
      payload: { tool_call_id: cid, tool_name: 'read' },
      created_at: baseTs + 60 + i * 100,
    });
    events.push({
      session_id: 's',
      seq: seq++,
      turn_idx: 0,
      event_type: 'tool_execution_end',
      payload: { tool_call_id: cid, tool_name: 'read', tool_result: { output: 'ok', is_error: false } },
      created_at: baseTs + 70 + i * 100,
    });
  }
  events.push({ session_id: 's', seq: seq++, turn_idx: 0, event_type: 'agent_end', payload: {}, created_at: baseTs + 999999 });
  return events;
}

const longTurn300 = generateLongSingleTurnEvents(300, 10); // ~4,200 events in 1 multi-step assistant turn!
const longTurn1000 = generateLongSingleTurnEvents(1000, 5); // ~9,000 events in 1 multi-step assistant turn!
const longTurn2000 = generateLongSingleTurnEvents(2000, 3); // ~14,000 events in 1 multi-step assistant turn!

describe('Reducer Replay Benchmarks', () => {
  bench('incremental applySessionEvent loop (40 turns, ~4000 events)', () => {
    let st = emptyStreamState();
    for (const ev of sample4000) {
      st = applySessionEvent(st, 'run_1', ev);
    }
    if (st.items.length === 0) throw new Error('unexpected');
  });

  bench('batch applySessionEvents (40 turns, ~4000 events)', () => {
    const st = applySessionEvents(emptyStreamState(), 'run_1', sample4000);
    if (st.items.length === 0) throw new Error('unexpected');
  });

  bench('incremental applySessionEvent loop (1 long turn, 300 tools, ~4200 events)', () => {
    let st = emptyStreamState();
    for (const ev of longTurn300) {
      st = applySessionEvent(st, 'run_1', ev);
    }
    if (st.items.length === 0) throw new Error('unexpected');
  });

  bench('batch applySessionEvents (1 long turn, 300 tools, ~4200 events)', () => {
    const st = applySessionEvents(emptyStreamState(), 'run_1', longTurn300);
    if (st.items.length === 0) throw new Error('unexpected');
  });

  bench('incremental applySessionEvent loop (1 long turn, 1000 tools, ~9000 events)', () => {
    let st = emptyStreamState();
    for (const ev of longTurn1000) {
      st = applySessionEvent(st, 'run_1', ev);
    }
    if (st.items.length === 0) throw new Error('unexpected');
  });

  bench('batch applySessionEvents (1 long turn, 1000 tools, ~9000 events)', () => {
    const st = applySessionEvents(emptyStreamState(), 'run_1', longTurn1000);
    if (st.items.length === 0) throw new Error('unexpected');
  });

  bench('incremental applySessionEvent loop (1 long turn, 2000 tools, ~14000 events)', () => {
    let st = emptyStreamState();
    for (const ev of longTurn2000) {
      st = applySessionEvent(st, 'run_1', ev);
    }
    if (st.items.length === 0) throw new Error('unexpected');
  });

  bench('batch applySessionEvents (1 long turn, 2000 tools, ~14000 events)', () => {
    const st = applySessionEvents(emptyStreamState(), 'run_1', longTurn2000);
    if (st.items.length === 0) throw new Error('unexpected');
  });
});
