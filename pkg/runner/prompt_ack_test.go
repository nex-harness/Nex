package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/protocol"
)

type ackTestProvider struct{}

func (ackTestProvider) Driver() ai.Driver { return ai.DriverAnthropic }

func (ackTestProvider) Stream(_ context.Context, _ *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 4)
	go func() {
		defer close(ch)
		msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock("ok")}}
		ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: "ok"}
		ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn, Usage: ai.Usage{InputTokens: 10, OutputTokens: 1}}
	}()
	return ch, nil
}

func TestRunnerAcknowledgesSessionPromptBeforeExecution(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ackCh := make(chan protocol.Envelope, 1)
	upgrader := websocket.AcceptOptions{InsecureSkipVerify: true}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &upgrader)
		if err != nil {
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		// Read runner.hello
		if _, _, err := ws.Read(ctx); err != nil {
			return
		}
		welcome, _ := protocol.NewEnvelope(protocol.TypeRunnerWelcome, protocol.RunnerWelcomePayload{
			RunnerID:      "run_ack_unit",
			ServerVersion: "0.13.0",
		})
		rawWelcome, _ := json.Marshal(welcome)
		if err := ws.Write(ctx, websocket.MessageText, rawWelcome); err != nil {
			return
		}
		prompt, _ := protocol.NewEnvelope(protocol.TypeSessionPrompt, protocol.PromptPayload{
			SessionID: "sess_ack_unit",
			RunnerID:  "run_ack_unit",
			PromptID:  "p1",
			Text:      "hello",
		})
		prompt.ID = "cli_prompt_ack_test"
		prompt.SessionID = "sess_ack_unit"
		prompt.RunnerID = "run_ack_unit"
		rawPrompt, _ := json.Marshal(prompt)
		if err := ws.Write(ctx, websocket.MessageText, rawPrompt); err != nil {
			return
		}
		for {
			_, raw, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == protocol.TypeSessionPromptAck && env.ReplyTo == prompt.ID {
				select {
				case ackCh <- env:
				default:
				}
				return
			}
		}
	}))
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	node, err := NewNode(Config{
		RunnerID:         "run_ack_unit",
		Name:             "Ack Unit Runner",
		ServerWSURL:      wsURL,
		DataDir:          t.TempDir(),
		WorkspaceDefault: t.TempDir(),
		ProviderOverride: ackTestProvider{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	go node.StartConnectLoop(ctx)

	select {
	case env := <-ackCh:
		var payload protocol.PromptAckPayload
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			t.Fatalf("decode prompt ack: %v", err)
		}
		if payload.SessionID != "sess_ack_unit" || env.RunnerID != "run_ack_unit" {
			t.Fatalf("unexpected prompt ack payload: %+v env=%+v", payload, env)
		}
	case <-ctx.Done():
		t.Fatal("runner did not acknowledge session.prompt")
	}
}
