package channel

import (
	"context"

	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

// SessionBridge decouples pkg/channel from pkg/server so the Channel Hub drives the exact
// same Server session pipeline and real-time event stream as Web/Desktop/Mobile clients.
type SessionBridge interface {
	DispatchSessionPrompt(ctx context.Context, p protocol.PromptPayload) (string, error)
	AbortSessionHeadless(ctx context.Context, sessionID string) bool
	ResolveApprovalHeadless(ctx context.Context, sessionID string, payload protocol.ApprovalResolvePayload) error
	ResolveUIPromptHeadless(ctx context.Context, sessionID string, payload protocol.UIResolvePayload) error
	SubscribeSessionEvents(id string, fn func(sessionID string, ev store.SessionEvent))
	UnsubscribeSessionEvents(id string)
	IsRunnerOnline(runnerID string) bool
	TranscribeAudioBytes(ctx context.Context, filename string, data []byte) (string, error)
}

// InboundAttachment describes a platform media reference parsed by an im.channel plugin.
type InboundAttachment struct {
	ID        string            `json:"id,omitempty"`
	Kind      string            `json:"kind"` // "image" | "audio" | "video" | "file"
	Filename  string            `json:"filename,omitempty"`
	MimeType  string            `json:"mime_type,omitempty"`
	SizeBytes int64             `json:"size_bytes,omitempty"`
	FileID    string            `json:"file_id,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Metadata  map[string]any    `json:"metadata,omitempty"`
}

// InboundEvent is the canonical platform-agnostic inbound event emitted by im.channel plugins.
type InboundEvent struct {
	EventID       string              `json:"event_id,omitempty"`
	Kind          string              `json:"kind,omitempty"`      // "message" | "callback" | "command"
	ChatType      string              `json:"chat_type,omitempty"` // "private" | "group" | "thread"
	ChatID        string              `json:"chat_id"`
	ThreadID      string              `json:"thread_id,omitempty"`
	UserID        string              `json:"user_id"`
	DisplayName   string              `json:"display_name,omitempty"`
	MessageID     string              `json:"message_id,omitempty"`
	InteractionID string              `json:"interaction_id,omitempty"`
	Text          string              `json:"text,omitempty"`
	CallbackData  string              `json:"callback_data,omitempty"`
	MentionedBot  bool                `json:"mentioned_bot,omitempty"`
	Attachments   []InboundAttachment `json:"attachments,omitempty"`
	Metadata      map[string]any      `json:"metadata,omitempty"`
}

// SelectionOption defines one selectable button or menu choice rendered by a channel plugin.
type SelectionOption struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Description  string `json:"description,omitempty"`
	CallbackData string `json:"callback_data"`
}

// SelectionPrompt represents an interactive prompt (menu, tool approval, question, plan approval).
type SelectionPrompt struct {
	Token              string            `json:"token"`
	Title              string            `json:"title,omitempty"`
	Action             string            `json:"action"` // "runner" | "workspace" | "session" | "model_provider" | "model" | "mode" | "think" | "reply" | "approval" | "ui_prompt" | "plan_approval"
	Options            []SelectionOption `json:"options"`
	ShowCancel         bool              `json:"show_cancel,omitempty"`
	CancelLabel        string            `json:"cancel_label,omitempty"`
	CancelCallbackData string            `json:"cancel_callback_data,omitempty"`
}

// OutboundMessage is the canonical outbound payload passed to plugin send() / edit().
type OutboundMessage struct {
	ChatID           string           `json:"chat_id"`
	ChatType         string           `json:"chat_type,omitempty"`
	ThreadID         string           `json:"thread_id,omitempty"`
	ReplyToMessageID string           `json:"reply_to_message_id,omitempty"`
	Text             string           `json:"text"`
	Selection        *SelectionPrompt `json:"selection,omitempty"`
	ClearSelection   bool             `json:"clear_selection,omitempty"`
	Format           string           `json:"format,omitempty"` // "markdown" | "plain"
}

// SendResult is returned by plugin send().
type SendResult struct {
	MessageID string `json:"message_id,omitempty"`
}

// TypingTarget identifies where to display a transient typing indicator.
type TypingTarget struct {
	ChatID    string `json:"chat_id"`
	ThreadID  string `json:"thread_id,omitempty"`
	MessageID string `json:"message_id,omitempty"`
}

// CommandDescriptor describes a slash command synchronized with platforms that support menus.
type CommandDescriptor struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// WebhookRequest carries an inbound HTTP webhook request to plugin onWebhook().
type WebhookRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   map[string]string `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body"`
}

// WebhookResponse is returned by plugin onWebhook().
type WebhookResponse struct {
	Status  int               `json:"status,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Events  []InboundEvent    `json:"events,omitempty"`
}

// ProbeResult is returned by plugin probe() when testing bot credentials and connectivity.
type ProbeResult struct {
	OK       bool   `json:"ok"`
	BotID    string `json:"bot_id,omitempty"`
	BotName  string `json:"bot_name,omitempty"`
	Username string `json:"username,omitempty"`
	Message  string `json:"message,omitempty"`
}

// BindCodeResult represents a short-lived one-time code for `/bind <code>`.
type BindCodeResult struct {
	InstanceID string `json:"instance_id"`
	Code       string `json:"code"`
	ExpiresAt  int64  `json:"expires_at"`
}

// DriverInfo summarizes an installed enabled im.channel plugin available to create bot instances.
type DriverInfo struct {
	ID             string                      `json:"id"`
	Name           string                      `json:"name"`
	Version        string                      `json:"version"`
	Description    string                      `json:"description,omitempty"`
	Icon           string                      `json:"icon,omitempty"`
	Enabled        bool                        `json:"enabled"`
	Channel        *appplugin.ChannelManifest  `json:"channel,omitempty"`
	SettingsSchema []appplugin.SettingField    `json:"settings_schema,omitempty"`
	Permissions    []string                    `json:"permissions,omitempty"`
}

// InstanceView enriches a stored ChannelInstanceRecord with live runtime status and binding count.
type InstanceView struct {
	store.ChannelInstanceRecord
	DriverName   string                     `json:"driver_name,omitempty"`
	Transports   []string                   `json:"transports,omitempty"`
	Capabilities *appplugin.ChannelCapabilities `json:"capabilities,omitempty"`
	BindingCount int                        `json:"binding_count"`
	LiveStatus   string                     `json:"live_status,omitempty"`
	LiveError    string                     `json:"live_error,omitempty"`
}
