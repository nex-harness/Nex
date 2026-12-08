package display

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// WebRTCSession owns one RTCPeerConnection + TrackLocalStaticSample + DataChannel
// streaming encoded H.264 / H.265 / AV1 frames from nex-display to a Web/Desktop client.
type WebRTCSession struct {
	streamID   string
	sessionID  string
	codec      string
	pc         *webrtc.PeerConnection
	videoTrack *webrtc.TrackLocalStaticSample

	mu          sync.Mutex
	dc          *webrtc.DataChannel
	lastPTSUs   uint64
	closed      bool
	onInput     func(InputEvent)
	onICE       func(WebRTCICEPayload)
	onForceIDR  func()
	onClose     func()
}

// SelectCodec picks the optimal video codec according to Spec 19 §4.2:
// hardware encoders beat software encoders; user preference overrides when available; H.264 is always fallback.
func SelectCodec(available []CodecCapability, pref string, offerSDP string) string {
	pref = strings.ToLower(strings.TrimSpace(pref))
	offerLower := strings.ToLower(offerSDP)
	clientSupports := func(codec string) bool {
		if offerLower == "" {
			return true
		}
		switch codec {
		case "h265", "hevc":
			return strings.Contains(offerLower, "h265") || strings.Contains(offerLower, "hevc")
		case "av1":
			return strings.Contains(offerLower, "av1")
		default:
			return strings.Contains(offerLower, "h264")
		}
	}

	if pref != "" && pref != "auto" {
		if pref == "hevc" {
			pref = "h265"
		}
		for _, c := range available {
			cn := strings.ToLower(c.Codec)
			if cn == "hevc" {
				cn = "h265"
			}
			if cn == pref && clientSupports(cn) {
				return cn
			}
		}
	}

	// Score: hardware (+100) + codec preference (h265/av1/h264)
	best := "h264"
	bestScore := -1
	for _, c := range available {
		cn := strings.ToLower(c.Codec)
		if cn == "hevc" {
			cn = "h265"
		}
		if !clientSupports(cn) {
			continue
		}
		score := c.Priority
		if strings.EqualFold(c.Accel, "hardware") {
			score += 100
		}
		switch cn {
		case "h265":
			score += 20
		case "av1":
			score += 15
		case "h264":
			score += 10
		}
		if score > bestScore {
			bestScore = score
			best = cn
		}
	}
	return best
}

func mimeForCodec(codec string) string {
	switch strings.ToLower(codec) {
	case "h265", "hevc":
		return webrtc.MimeTypeH265
	case "av1":
		return webrtc.MimeTypeAV1
	default:
		return webrtc.MimeTypeH264
	}
}

func NewWebRTCSession(
	sessionID, streamID, codec string,
	iceServers []protocol.ICEServerConfig,
	onInput func(InputEvent),
	onICE func(WebRTCICEPayload),
	onForceIDR func(),
	onClose func(),
) (*WebRTCSession, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		return nil, fmt.Errorf("register default codecs: %w", err)
	}
	// Ensure H.265 is registered alongside default H.264/AV1/VP8/VP9.
	_ = m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeH265,
			ClockRate: 90000,
			RTCPFeedback: []webrtc.RTCPFeedback{
				{Type: "nack"},
				{Type: "nack", Parameter: "pli"},
				{Type: "ccm", Parameter: "fir"},
			},
		},
		PayloadType: 126,
	}, webrtc.RTPCodecTypeVideo)

	api := webrtc.NewAPI(webrtc.WithMediaEngine(m))

	var webrtcICE []webrtc.ICEServer
	for _, srv := range iceServers {
		if len(srv.URLs) == 0 {
			continue
		}
		s := webrtc.ICEServer{URLs: srv.URLs}
		if srv.Username != "" {
			s.Username = srv.Username
			s.Credential = srv.Credential
			s.CredentialType = webrtc.ICECredentialTypePassword
		}
		webrtcICE = append(webrtcICE, s)
	}
	if len(webrtcICE) == 0 {
		webrtcICE = []webrtc.ICEServer{{URLs: []string{"stun:stun.l.google.com:19302"}}}
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: webrtcICE})
	if err != nil {
		return nil, fmt.Errorf("new peer connection: %w", err)
	}

	track, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: mimeForCodec(codec)},
		"video",
		"nex-display-"+streamID,
	)
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("new video track: %w", err)
	}
	rtpSender, err := pc.AddTrack(track)
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("add video track: %w", err)
	}

	s := &WebRTCSession{
		streamID:   streamID,
		sessionID:  sessionID,
		codec:      codec,
		pc:         pc,
		videoTrack: track,
		onInput:    onInput,
		onICE:      onICE,
		onForceIDR: onForceIDR,
		onClose:    onClose,
	}

	// Read RTCP feedback (PLI/FIR) to trigger immediate IDR keyframes on packet loss.
	go func() {
		rtcpBuf := make([]byte, 1500)
		for {
			n, _, rtcpErr := rtpSender.Read(rtcpBuf)
			if rtcpErr != nil {
				return
			}
			pkts, err := rtcp.Unmarshal(rtcpBuf[:n])
			if err != nil {
				continue
			}
			for _, pkt := range pkts {
				switch pkt.(type) {
				case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
					if s.onForceIDR != nil {
						s.onForceIDR()
					}
				}
			}
		}
	}()

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil || s.onICE == nil {
			return
		}
		init := c.ToJSON()
		payload := WebRTCICEPayload{
			SessionID: sessionID,
			StreamID:  streamID,
			Candidate: init.Candidate,
		}
		if init.SDPMid != nil {
			payload.SDPMid = *init.SDPMid
		}
		if init.SDPMLineIndex != nil {
			idx := *init.SDPMLineIndex
			payload.MLineIdx = &idx
		}
		s.onICE(payload)
	})

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		s.mu.Lock()
		s.dc = dc
		s.mu.Unlock()
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if s.onInput == nil {
				return
			}
			var ev InputEvent
			if json.Unmarshal(msg.Data, &ev) == nil {
				if ev.SessionID == "" {
					ev.SessionID = sessionID
				}
				if ev.StreamID == "" {
					ev.StreamID = streamID
				}
				s.onInput(ev)
			}
		})
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			if s.onForceIDR != nil {
				s.onForceIDR()
			}
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			s.Close()
		}
	})

	return s, nil
}

func (s *WebRTCSession) HandleOffer(sdp string) (WebRTCAnswerPayload, error) {
	if err := s.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  sdp,
	}); err != nil {
		return WebRTCAnswerPayload{}, fmt.Errorf("set remote offer: %w", err)
	}
	answer, err := s.pc.CreateAnswer(nil)
	if err != nil {
		return WebRTCAnswerPayload{}, fmt.Errorf("create answer: %w", err)
	}
	if err := s.pc.SetLocalDescription(answer); err != nil {
		return WebRTCAnswerPayload{}, fmt.Errorf("set local answer: %w", err)
	}
	return WebRTCAnswerPayload{
		SessionID: s.sessionID,
		StreamID:  s.streamID,
		SDP:       answer.SDP,
		Type:      "answer",
		Codec:     s.codec,
	}, nil
}

func (s *WebRTCSession) AddICECandidate(payload WebRTCICEPayload) error {
	init := webrtc.ICECandidateInit{Candidate: payload.Candidate}
	if payload.SDPMid != "" {
		mid := payload.SDPMid
		init.SDPMid = &mid
	}
	if payload.MLineIdx != nil {
		idx := *payload.MLineIdx
		init.SDPMLineIndex = &idx
	}
	return s.pc.AddICECandidate(init)
}

func (s *WebRTCSession) WriteVideoPacket(pkt VideoPacket) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	dur := 33 * time.Millisecond
	if s.lastPTSUs > 0 && pkt.PTSUs > s.lastPTSUs {
		diff := time.Duration(pkt.PTSUs-s.lastPTSUs) * time.Microsecond
		if diff > 0 && diff < time.Second {
			dur = diff
		}
	}
	s.lastPTSUs = pkt.PTSUs
	s.mu.Unlock()

	return s.videoTrack.WriteSample(media.Sample{
		Data:     pkt.Data,
		Duration: dur,
	})
}

func (s *WebRTCSession) SendControl(msg any) error {
	s.mu.Lock()
	dc := s.dc
	s.mu.Unlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return nil
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return dc.SendText(string(b))
}

func (s *WebRTCSession) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	onClose := s.onClose
	s.mu.Unlock()

	_ = s.pc.Close()
	if onClose != nil {
		onClose()
	}
}
