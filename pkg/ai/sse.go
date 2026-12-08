package ai

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"time"
)

// ErrStreamEndedEmpty indicates the upstream closed the stream without a terminal
// completion event and without producing any content (e.g. a proxy dropped the
// connection). It is treated as a transient, retryable failure rather than an empty reply.
var ErrStreamEndedEmpty = errors.New("upstream stream ended without completion or content")

// heartbeatInterval throttles StreamEventPing so keepalive frames reset idle
// watchdogs without adding a channel send for every delta.
const heartbeatInterval = 5 * time.Second

// newHeartbeat returns a func that emits a StreamEventPing at most once per heartbeatInterval.
// It returns false only when emit fails (consumer gone / context canceled).
func newHeartbeat(emit func(StreamEvent) bool) func() bool {
	var last time.Time
	return func() bool {
		now := time.Now()
		if now.Sub(last) < heartbeatInterval {
			return true
		}
		last = now
		return emit(StreamEvent{Type: StreamEventPing})
	}
}

// SSEFrame represents a single Server-Sent Events message frame.
type SSEFrame struct {
	Event   string
	Data    string
	Comment bool // standalone ":" comment line (commonly used as keepalive)
}

// SSEScanner reads arbitrarily large SSE frames without the 64KB bufio.Scanner limit.
type SSEScanner struct {
	r       *bufio.Reader
	lineBuf []byte
	dataBuf bytes.Buffer
}

// NewSSEScanner creates an SSEScanner over r with a 64KB initial read buffer.
func NewSSEScanner(r io.Reader) *SSEScanner {
	return &SSEScanner{
		r:       bufio.NewReaderSize(r, 64*1024),
		lineBuf: make([]byte, 0, 512),
	}
}

var (
	sseEventField = []byte("event")
	sseDataField  = []byte("data")
)

// Next reads the next complete SSE frame until a blank line or EOF.
// Returns io.EOF when the stream ends cleanly with no pending frame.
func (s *SSEScanner) Next(ctx context.Context) (SSEFrame, error) {
	var eventName string
	s.dataBuf.Reset()
	hasData := false

	for {
		if err := ctx.Err(); err != nil {
			return SSEFrame{}, err
		}

		line, err := s.readFullLineBytes()
		if err != nil && err != io.EOF {
			return SSEFrame{}, err
		}

		trimmed := bytes.TrimRight(line, "\r\n")

		if len(trimmed) == 0 {
			if hasData || eventName != "" {
				return SSEFrame{
					Event: eventName,
					Data:  s.dataBuf.String(),
				}, nil
			}
			if err == io.EOF {
				return SSEFrame{}, io.EOF
			}
			continue
		}

		if trimmed[0] == ':' {
			if !hasData && eventName == "" {
				return SSEFrame{Comment: true}, nil
			}
		} else {
			field, val, hasColon := bytes.Cut(trimmed, []byte(":"))
			if hasColon && len(val) > 0 && val[0] == ' ' {
				val = val[1:]
			}
			if bytes.Equal(field, sseEventField) {
				eventName = string(val)
			} else if bytes.Equal(field, sseDataField) {
				if hasData {
					s.dataBuf.WriteByte('\n')
				}
				s.dataBuf.Write(val)
				hasData = true
			}
		}

		if err == io.EOF {
			if hasData || eventName != "" {
				return SSEFrame{
					Event: eventName,
					Data:  s.dataBuf.String(),
				}, nil
			}
			return SSEFrame{}, io.EOF
		}
	}
}

func (s *SSEScanner) readFullLineBytes() ([]byte, error) {
	chunk, isPrefix, err := s.r.ReadLine()
	if !isPrefix || err != nil {
		return chunk, err
	}
	s.lineBuf = append(s.lineBuf[:0], chunk...)
	for {
		chunk, isPrefix, err = s.r.ReadLine()
		if len(chunk) > 0 {
			s.lineBuf = append(s.lineBuf, chunk...)
		}
		if err != nil || !isPrefix {
			return s.lineBuf, err
		}
	}
}
