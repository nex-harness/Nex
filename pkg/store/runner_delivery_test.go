package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestRunnerDeliveryReplayedAfterRestart(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ev := SessionEvent{SessionID: "s", Seq: 1, EventType: "message_end", CreatedAt: 100, Payload: json.RawMessage(`{"example":1}`)}
	if _, err := s.AppendSessionEvent(ctx, ev, false); err != nil {
		t.Fatal(err)
	}
	first, err := s.AppendRunnerEvent(ctx, ev, "r", 5)
	if err != nil || first.Seq != 2 {
		t.Fatalf("server seq=%d err=%v", first.Seq, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	retry, err := s.AppendRunnerEvent(ctx, ev, "r", 5)
	if err != nil || retry.Seq != 0 {
		t.Fatalf("replayed duplicate %+v err=%v", retry, err)
	}
	other, err := s.AppendRunnerEvent(ctx, ev, "other", 5)
	if err != nil || other.Seq != 3 {
		t.Fatalf("independent runner delivery %+v err=%v", other, err)
	}
	old, err := s.AppendRunnerEvent(ctx, ev, "r", 0)
	if err != nil || old.Seq != 4 {
		t.Fatalf("legacy delivery %+v err=%v", old, err)
	}
	rows, err := s.ListSessionEventsAfter(ctx, "s", 0)
	if err != nil || len(rows) != 4 {
		t.Fatalf("saved events=%d err=%v", len(rows), err)
	}
}
