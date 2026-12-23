package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/store"
)

type wsConfigSpec struct {
	URL                 string            `json:"url"`
	Headers             map[string]string `json:"headers,omitempty"`
	HeartbeatIntervalMS int               `json:"heartbeat_interval_ms,omitempty"`
}

type wsHookResult struct {
	Events              []InboundEvent `json:"events,omitempty"`
	SendFrames          []any          `json:"send_frames,omitempty"`
	StatePatch          map[string]any `json:"state_patch,omitempty"`
	HeartbeatIntervalMS int            `json:"heartbeat_interval_ms,omitempty"`
	Reconnect           bool           `json:"reconnect,omitempty"`
	Error               string         `json:"error,omitempty"`
}

func (h *Hub) runWSLoop(ctx context.Context, inst store.ChannelInstanceRecord, m *appplugin.Manifest, secrets map[string]string) {
	transportState := map[string]any{}
	if fresh, err := h.store.GetChannelInstance(ctx, inst.ID); err == nil && fresh != nil && fresh.TransportState != nil {
		for k, v := range fresh.TransportState {
			transportState[k] = v
		}
	}

	backoff := 2 * time.Second
	for ctx.Err() == nil {
		rawCfg, err := h.plugins.ExecChannelFn(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "getWSConfig", transportState)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			h.setInstanceStatus(ctx, inst.ID, "error", "getWSConfig: "+err.Error(), 0)
			if !sleepWithContext(ctx, backoff) {
				return
			}
			backoff = minDuration(backoff*2, 30*time.Second)
			continue
		}
		var wsCfg wsConfigSpec
		if b, mErr := json.Marshal(rawCfg); mErr == nil {
			_ = json.Unmarshal(b, &wsCfg)
		}
		if strings.TrimSpace(wsCfg.URL) == "" {
			h.setInstanceStatus(ctx, inst.ID, "error", "getWSConfig returned empty url", 0)
			if !sleepWithContext(ctx, 5*time.Second) {
				return
			}
			continue
		}
		if pErr := appplugin.CheckWSPermission(m, wsCfg.URL); pErr != nil {
			h.setInstanceStatus(ctx, inst.ID, "error", pErr.Error(), 0)
			if !sleepWithContext(ctx, 10*time.Second) {
				return
			}
			continue
		}

		dialCtx, dialCancel := context.WithTimeout(ctx, 20*time.Second)
		hdr := http.Header{}
		for k, v := range wsCfg.Headers {
			hdr.Set(k, v)
		}
		conn, _, dialErr := websocket.Dial(dialCtx, wsCfg.URL, &websocket.DialOptions{
			HTTPHeader: hdr,
			HTTPClient: h.httpClient,
		})
		dialCancel()
		if dialErr != nil {
			if ctx.Err() != nil {
				return
			}
			h.setInstanceStatus(ctx, inst.ID, "error", "websocket dial failed: "+dialErr.Error(), 0)
			if !sleepWithContext(ctx, backoff) {
				return
			}
			backoff = minDuration(backoff*2, 30*time.Second)
			continue
		}
		conn.SetReadLimit(4 << 20)
		backoff = 2 * time.Second
		h.setInstanceStatus(ctx, inst.ID, "connected", "", 0)

		connErr := h.serveWSConn(ctx, conn, inst, m, secrets, transportState, wsCfg.HeartbeatIntervalMS)
		_ = conn.Close(websocket.StatusNormalClosure, "reconnect")
		if ctx.Err() != nil {
			return
		}
		if connErr != nil {
			h.setInstanceStatus(ctx, inst.ID, "error", connErr.Error(), 0)
		}
		if !sleepWithContext(ctx, backoff) {
			return
		}
		backoff = minDuration(backoff*2, 30*time.Second)
	}
}

func (h *Hub) serveWSConn(
	ctx context.Context,
	conn *websocket.Conn,
	inst store.ChannelInstanceRecord,
	m *appplugin.Manifest,
	secrets map[string]string,
	transportState map[string]any,
	initialHeartbeatMS int,
) error {
	connCtx, cancelConn := context.WithCancel(ctx)
	defer cancelConn()

	var writeMu sync.Mutex
	sendFrame := func(frame any) error {
		var payload []byte
		switch v := frame.(type) {
		case string:
			payload = []byte(v)
		default:
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			payload = b
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wCtx, wCancel := context.WithTimeout(connCtx, 10*time.Second)
		defer wCancel()
		return conn.Write(wCtx, websocket.MessageText, payload)
	}

	var stateMu sync.Mutex
	applyStatePatch := func(patch map[string]any) {
		if len(patch) == 0 {
			return
		}
		stateMu.Lock()
		for k, v := range patch {
			if v == nil {
				delete(transportState, k)
			} else {
				transportState[k] = v
			}
		}
		snapshot := make(map[string]any, len(transportState))
		for k, v := range transportState {
			snapshot[k] = v
		}
		stateMu.Unlock()
		_ = h.store.UpdateChannelInstanceTransportState(connCtx, inst.ID, snapshot)
	}

	copyState := func() map[string]any {
		stateMu.Lock()
		defer stateMu.Unlock()
		cp := make(map[string]any, len(transportState))
		for k, v := range transportState {
			cp[k] = v
		}
		return cp
	}

	hbIntervalCh := make(chan time.Duration, 4)
	updateHeartbeat := func(ms int) {
		if ms > 0 {
			select {
			case hbIntervalCh <- time.Duration(ms) * time.Millisecond:
			default:
			}
		}
	}

	// Optional onWSOpen hook
	if found, openRaw, openErr := h.plugins.ExecChannelFnOptional(connCtx, inst.PluginID, inst.ID, inst.Config, secrets, "onWSOpen", copyState()); openErr != nil {
		return openErr
	} else if found && openRaw != nil {
		res := decodeWSHookResult(openRaw)
		applyStatePatch(res.StatePatch)
		updateHeartbeat(res.HeartbeatIntervalMS)
		for _, f := range res.SendFrames {
			if sErr := sendFrame(f); sErr != nil {
				return sErr
			}
		}
	}

	if initialHeartbeatMS > 0 {
		updateHeartbeat(initialHeartbeatMS)
	}

	// Heartbeat goroutine
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		var ticker *time.Ticker
		var tickCh <-chan time.Time
		defer func() {
			if ticker != nil {
				ticker.Stop()
			}
		}()
		for {
			select {
			case <-connCtx.Done():
				return
			case d := <-hbIntervalCh:
				if ticker != nil {
					ticker.Stop()
				}
				if d < 500*time.Millisecond {
					d = 500 * time.Millisecond
				}
				ticker = time.NewTicker(d)
				tickCh = ticker.C
			case <-tickCh:
				found, hbRaw, hbErr := h.plugins.ExecChannelFnOptional(connCtx, inst.PluginID, inst.ID, inst.Config, secrets, "onWSHeartbeat", copyState())
				if hbErr != nil || !found || hbRaw == nil {
					continue
				}
				res := decodeWSHookResult(hbRaw)
				applyStatePatch(res.StatePatch)
				for _, f := range res.SendFrames {
					if sErr := sendFrame(f); sErr != nil {
						cancelConn()
						return
					}
				}
			}
		}
	}()
	defer func() {
		cancelConn()
		<-hbDone
	}()

	for {
		_, data, err := conn.Read(connCtx)
		if err != nil {
			return err
		}
		rawRes, callErr := h.plugins.ExecChannelFn(connCtx, inst.PluginID, inst.ID, inst.Config, secrets, "onWSMessage", string(data), copyState())
		if callErr != nil {
			h.setInstanceStatus(connCtx, inst.ID, "error", "onWSMessage: "+callErr.Error(), 0)
			continue
		}
		res := decodeWSHookResult(rawRes)
		applyStatePatch(res.StatePatch)
		if res.HeartbeatIntervalMS > 0 {
			updateHeartbeat(res.HeartbeatIntervalMS)
		}
		for _, f := range res.SendFrames {
			if sErr := sendFrame(f); sErr != nil {
				return sErr
			}
		}
		for _, ev := range res.Events {
			_ = h.HandleInbound(connCtx, inst, m, secrets, ev)
		}
		if len(res.Events) > 0 {
			h.setInstanceStatus(connCtx, inst.ID, "connected", "", time.Now().UnixMilli())
		}
		if res.Error != "" {
			h.setInstanceStatus(connCtx, inst.ID, "error", res.Error, 0)
		}
		if res.Reconnect {
			return nil
		}
	}
}

func decodeWSHookResult(raw any) wsHookResult {
	var out wsHookResult
	if raw == nil {
		return out
	}
	if b, err := json.Marshal(raw); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}
