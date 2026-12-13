package store

import "context"

// PromptHistory returns the last full checkpoint and its suffix. Earlier
// successful todo updates survive compaction, so include the last one too.
// Both reads share one SQLite snapshot, including after rewind or truncation.
func (s *Store) PromptHistory(ctx context.Context, id string) ([]SessionEvent, error) {
	rows, err := s.mainDB.QueryContext(ctx, `
 WITH checkpoint AS (
   SELECT COALESCE((SELECT seq FROM session_events
     WHERE session_id=?1 AND event_type='compaction'
       AND CASE WHEN json_valid(payload_json) THEN json_array_length(payload_json,'$.compacted_messages') > 0 END
     ORDER BY seq DESC LIMIT 1), 0) AS start
 )
 SELECT seq, event_type, payload_json FROM session_events
 WHERE session_id=?1 AND seq >= (SELECT start FROM checkpoint)
   AND event_type IN ('compaction','message_end','turn_end','tool_execution_end')
 UNION ALL
 SELECT seq, event_type, payload_json FROM session_events
 WHERE session_id=?1 AND seq=(SELECT seq FROM session_events
   WHERE session_id=?1 AND seq < (SELECT start FROM checkpoint) AND event_type='tool_execution_end'
     AND instr(payload_json,'"todo_write"')>0
     AND CASE WHEN json_valid(payload_json) THEN json_extract(payload_json,'$.tool_name')='todo_write'
       AND json_type(payload_json,'$.tool_result.metadata.todos')='array'
       AND NOT COALESCE(json_extract(payload_json,'$.tool_result.is_error'),0) END
   ORDER BY seq DESC LIMIT 1)
 ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []SessionEvent
	for rows.Next() {
		var ev SessionEvent
		var payload string
		if err := rows.Scan(&ev.Seq, &ev.EventType, &payload); err != nil {
			return nil, err
		}
		ev.SessionID = id
		ev.Payload = []byte(payload)
		events = append(events, ev)
	}
	return events, rows.Err()
}
