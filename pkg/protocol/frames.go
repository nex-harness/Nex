package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
	"github.com/nex-harness/nex/pkg/sysmetrics"
)

const (
	ProtocolVersion          = 1
	MinRunnerProtocolVersion = 1
)

// CapabilityMCPRelay means the runner can execute mcp.remote_call frames relayed by the Server
// on behalf of other runners (cross-runner MCP sharing).
const CapabilityMCPRelay = "mcp_relay_v1"

// CapabilityTeamworkV1 means the runner supports cross-runner subagent delegation and environment discovery.
const CapabilityTeamworkV1 = "teamwork_v1"

// CapabilityACPV1 means the runner supports Agent Client Protocol (ACP) agent probing, login, and execution.
const CapabilityACPV1 = "acp_v1"

// CapabilityMetricsV1 means the runner supports on-demand process/host resource metrics sampling and GC triggers.
const CapabilityMetricsV1 = "metrics_v1"

// DefaultRunnerCapabilities advertises core runner capabilities for server-side compatibility gating.
var DefaultRunnerCapabilities = []string{"self_update_v1", "ask_user_v2", "browser_v1", CapabilityMCPRelay, CapabilityTeamworkV1, CapabilityACPV1, CapabilityMetricsV1}

// IsDevVersion reports whether a runner or server build string represents a development build.
func IsDevVersion(version string) bool {
	v := strings.TrimSpace(version)
	return v == "" || v == "dev" || strings.Contains(v, "-dev") || strings.Contains(v, "-dirty")
}

// Frame Types exchanged over /ws/runner and /ws/client.
const (
	// Handshake & Sync
	TypeRunnerHello            = "runner.hello"
	TypeRunnerWelcome          = "runner.welcome"
	TypeRunnerUpdate           = "runner.update"
	TypeRunnerUpdateStatus     = "runner.update_status"
	TypeRunnerRestart          = "runner.restart"
	TypeRunnerPermission       = "runner.permission"
	TypeRunnerPermissionResult = "runner.permission_result"
	TypeRunnerSpeedtest        = "runner.speedtest"
	TypeRunnerSpeedtestResult  = "runner.speedtest_result"
	TypeRunnerMetrics          = "runner.metrics"
	TypeRunnerMetricsResult    = "runner.metrics_result"
	TypeConfigSync             = "config.sync"
	TypeOutboxAck              = "outbox.ack"
	TypeRunnerStatus           = "runner.status"

	// Client Subscription & Session Control
	TypeClientSubscribe   = "client.subscribe"
	TypeClientUnsubscribe = "client.unsubscribe"
	TypeClientPing        = "client.ping"
	TypeClientPong        = "client.pong"
	TypeClientNotify      = "client.notify"
	TypeSessionPrompt     = "session.prompt"
	TypeSessionPromptAck  = "session.prompt_ack"
	TypeSessionSteer      = "session.steer"
	TypeSessionFollowUp   = "session.follow_up"
	TypeSessionAbort      = "session.abort"
	TypeSessionConfig     = "session.config"
	TypeSessionBgTaskStop = "session.bg_task_stop"
	TypeSessionEvent      = "session.event"
	TypeSessionForkSync   = "session.fork_sync"
	TypeSessionRewind     = "session.rewind"
	TypeMemorySync        = "memory.sync"

	// Remote Approval & Remote Plugin UI (ctx.ui)
	TypeApprovalResolve = "approval.resolve"
	TypeUIResolve       = "ui.resolve"

	// On-demand CAS Trace Blob Pull & Remote Server-Hosted MCP Call
	TypeBlobFetch            = "blob.fetch"
	TypeBlobData             = "blob.data"
	TypeStorageOptimize      = "storage.optimize"
	TypeStorageOptimizeReply = "storage.optimize_reply"
	TypeMCPRemoteCall        = "mcp.remote_call"
	TypeMCPRemoteResult      = "mcp.remote_result"
	TypeSkillsDiscover           = "skills.discover"
	TypeSkillsExternalDiscover   = "skills.external_discover"
	TypeSkillsImport             = "skills.import"
	TypeExternalSessionsDiscover = "sessions.external_discover"
	TypeExternalSessionRead      = "sessions.external_read"
	TypeMCPDiscover              = "mcp.discover"
	TypeACPProbe             = "acp.probe"
	TypeACPLogin             = "acp.login"
	TypeACPInstall           = "acp.install"
	TypeACPUsage             = "acp.usage"
	TypeACPImageGen          = "acp.image.gen"
	TypeMCPProbe             = "mcp.probe"
	TypeCronRunNow           = "cron.run_now"
	TypeCronManage           = "cron.manage"
	TypeCredentialLocalSet   = "credential.local_set"
	TypeCredentialProbe      = "credential.probe"

	// Remote Workspace (Files Tree, Preview, Git Diff) & Remote PTY Control
	TypeWorkspaceReq   = "workspace.req"
	TypeWorkspaceResp  = "workspace.resp"
	TypeWorktreeReq    = "worktree.req"
	TypeWorktreeResp   = "worktree.resp"
	TypeWorktreeEvent  = "worktree.event"
	TypeSessionUpdated = "session.updated"
	TypePTYOpen       = "pty.open"
	TypePTYOpened     = "pty.opened"
	TypePTYResize     = "pty.resize"
	TypePTYClose      = "pty.close"
	TypePTYClosed     = "pty.closed"
	TypePTYList       = "pty.list"
	TypePTYListResp   = "pty.list_resp"

	// Remote Browser Use Control, Screencast & Provisioning
	TypeBrowserState     = "browser.state"
	TypeBrowserControl   = "browser.control"
	TypeBrowserInput     = "browser.input"
	TypeBrowserHandoff   = "browser.handoff"
	TypeBrowserProbe     = "browser.probe"
	TypeBrowserInstall   = "browser.install"
	TypeBrowserClearData = "browser.clear_data"

	// Unified Display Streaming (WebRTC + MJPEG fallback) & Computer Use (Spec 19)
	TypeDisplayProbe         = "display.probe"
	TypeDisplayInstall       = "display.install"
	TypeDisplaySessionStart  = "display.session.start"
	TypeDisplaySessionUpdate = "display.session.update"
	TypeDisplaySessionStop   = "display.session.stop"
	TypeDisplayState         = "display.state"
	TypeDisplayWebRTCOffer   = "display.webrtc.offer"
	TypeDisplayWebRTCAnswer  = "display.webrtc.answer"
	TypeDisplayWebRTCICE     = "display.webrtc.ice"
	TypeDisplayInput         = "display.input"
	TypeDisplayHandoff       = "display.handoff"

	// Legacy Computer Use aliases (kept for backward compatibility)
	TypeComputerState   = "computer.state"
	TypeComputerControl = "computer.control"
	TypeComputerInput   = "computer.input"
	TypeComputerHandoff = "computer.handoff"
	TypeComputerProbe   = "computer.probe"

	// Cross-Runner Delegation & Teamwork (Spec 20)
	TypeTeamRunnersList     = "team.runners_list"
	TypeTeamRunnersResult   = "team.runners_result"
	TypeTeamSyncProbe       = "team.sync_probe"
	TypeTeamSyncProbeResult = "team.sync_probe_result"
	TypeTeamSpawn           = "team.spawn"
	TypeTeamSpawnAck        = "team.spawn_ack"
	TypeTeamSteer           = "team.steer"
	TypeTeamProgress        = "team.progress"
	TypeTeamResult          = "team.result"
	TypeTeamCacheClear      = "team.cache_clear"
	TypeTeamCacheClearReply = "team.cache_clear_result"
	TypeTeamBoardOp         = "team.board_op"
	TypeTeamBoardResult     = "team.board_result"
	TypeTeamMailboxOp       = "team.mailbox_op"
	TypeTeamMailboxResult   = "team.mailbox_result"

	// Runner-hosted Plugin Catalog Sources (runner://<runner-id>/<path>)
	TypePluginCatalogFetch = "plugin.catalog.fetch"
	TypePluginBundleFetch  = "plugin.bundle.fetch"

	// Server-executed Plugin Tools (Runner -> Server RPC)
	TypePluginToolExec   = "plugin.tool_exec"
	TypePluginToolResult = "plugin.tool_result"

	TypeError = "error"
)

// Envelope is the self-describing JSON WebSocket message frame.
type Envelope struct {
	OutboxID  int64           `json:"outbox_id,omitempty"`
	V         int             `json:"v"`
	ID        string          `json:"id"`
	ReplyTo   string          `json:"reply_to,omitempty"`
	Type      string          `json:"type"`
	TS        int64           `json:"ts"`
	SessionID string          `json:"session_id,omitempty"`
	RunnerID  string          `json:"runner_id,omitempty"`
	Seq       uint64          `json:"seq,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// NewEnvelope creates a versioned Envelope marshaling payload as JSON.
func NewEnvelope(frameType string, payload any) (Envelope, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return Envelope{}, err
		}
		raw = b
	}
	return Envelope{
		V:       ProtocolVersion,
		ID:      "msg_" + uuid.NewString(),
		Type:    frameType,
		TS:      time.Now().UnixMilli(),
		Payload: raw,
	}, nil
}

// RunnerHelloPayload is sent by nex-runner immediately after opening /ws/runner.
type RunnerHelloPayload struct {
	RunnerID             string                    `json:"runner_id"`
	Name                 string                    `json:"name"`
	AuthToken            string                    `json:"auth_token"`
	Hostname             string                    `json:"hostname"`
	OS                   string                    `json:"os"`
	Arch                 string                    `json:"arch"`
	Shell                string                    `json:"shell"`
	Version              string                    `json:"version"`
	BuildSHA             string                    `json:"build_sha,omitempty"`
	BinarySHA256         string                    `json:"binary_sha256,omitempty"`
	ProtocolVersion      int                       `json:"protocol_version,omitempty"`
	Capabilities         []string                  `json:"capabilities,omitempty"`
	IsDev                bool                      `json:"is_dev,omitempty"`
	Elevated             bool                      `json:"elevated,omitempty"`
	FullDiskAccess       *bool                     `json:"full_disk_access,omitempty"`
	AppPath              string                    `json:"app_path,omitempty"`
	UpdateState          string                    `json:"update_state,omitempty"`
	UpdateError          string                    `json:"update_error,omitempty"`
	Tags                 []string                  `json:"tags,omitempty"`
	WorkspaceDefault     string                    `json:"workspace_default"`
	Environment          *RunnerEnvironmentProfile `json:"environment,omitempty"`
	SyncedConfigRev      int64                     `json:"synced_config_rev"`
	ActiveSessionsSynced bool                      `json:"active_sessions_synced,omitempty"`
	ActiveSessionIDs     []string                  `json:"active_session_ids,omitempty"`
}

// KnownRepoHint describes a git repository under a Runner's workspace with credentials stripped.
type KnownRepoHint struct {
	Path      string `json:"path"`
	RemoteURL string `json:"remote_url"`
	Branch    string `json:"branch,omitempty"`
}

// RunnerEnvironmentProfile captures a Runner's hardware, toolchains, MCPs, and git repositories.
type RunnerEnvironmentProfile struct {
	OS           string            `json:"os"`
	Arch         string            `json:"arch"`
	CPUCores     int               `json:"cpu_cores"`
	MemoryGB     int               `json:"memory_gb,omitempty"`
	GPU          string            `json:"gpu,omitempty"`
	HasGUI       bool              `json:"has_gui"`
	BrowserReady bool              `json:"browser_ready"`
	Toolchains   map[string]string `json:"toolchains,omitempty"`
	LocalMCPs    []string          `json:"local_mcps,omitempty"`
	KnownRepos   []KnownRepoHint   `json:"known_repos,omitempty"`
}

// TeamRunnersListPayload queries the Server for available runners and optional repo match hints.
type TeamRunnersListPayload struct {
	RepoRemoteURL string `json:"repo_remote_url,omitempty"`
}

// TeamRunnerInfo describes a candidate runner returned by team.runners_list.
type TeamRunnerInfo struct {
	RunnerID         string                    `json:"runner_id"`
	Name             string                    `json:"name"`
	Description      string                    `json:"description,omitempty"`
	Tags             []string                  `json:"tags,omitempty"`
	Status           string                    `json:"status"`
	LatencyMS        int64                     `json:"latency_ms,omitempty"`
	DelegationPolicy string                    `json:"delegation_policy"`
	WorkspaceDefault string                    `json:"workspace_default,omitempty"`
	MatchedRepoPath  string                    `json:"matched_repo_path,omitempty"`
	Environment      *RunnerEnvironmentProfile `json:"environment,omitempty"`
}

// TeamRunnersResultPayload returns all registered runners with live status and environment info.
type TeamRunnersResultPayload struct {
	Runners []TeamRunnerInfo `json:"runners"`
	Error   string           `json:"error,omitempty"`
}

// TeamSyncProbePayload asks a target Runner which snapshots exist in its persistent slots for RepoHash.
type TeamSyncProbePayload struct {
	TargetRunnerID string `json:"target_runner_id"`
	RepoHash       string `json:"repo_hash"`
	RepoRemoteURL  string `json:"repo_remote_url,omitempty"`
}

// TeamSyncProbeResultPayload returns cached commit heads for the requested repository hash.
type TeamSyncProbeResultPayload struct {
	RepoHash  string   `json:"repo_hash"`
	SlotHeads []string `json:"slot_heads,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// TeamSyncSpec carries workspace synchronization metadata for git_snapshot / files_cas / git_branch / none.
type TeamSyncSpec struct {
	Mode          string `json:"mode"` // "none" | "git_snapshot" | "files_cas" | "git_branch"
	RepoHash      string `json:"repo_hash,omitempty"`
	RepoRemoteURL string `json:"repo_remote_url,omitempty"`
	BundleID      string `json:"bundle_id,omitempty"`
	CommitSHA     string `json:"commit_sha,omitempty"`
	BaseSHA       string `json:"base_sha,omitempty"`
	BranchRef     string `json:"branch_ref,omitempty"`
	PreserveCache bool   `json:"preserve_cache,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
}

// TeamArtifactRef describes an uploaded artifact produced during a cross-runner or local run.
type TeamArtifactRef struct {
	ArtifactID  string `json:"artifact_id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"` // "binary" | "screenshot" | "log" | "report" | "other"
	MimeType    string `json:"mime_type,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	DownloadURL string `json:"download_url"`
	SizeBytes   int64  `json:"size_bytes"`
}

// TeamPatchRef describes code changes produced by a remote worker relative to its starting snapshot.
type TeamPatchRef struct {
	PatchID      string `json:"patch_id"`
	FilesChanged int    `json:"files_changed"`
	Additions    int    `json:"additions"`
	Deletions    int    `json:"deletions"`
	DiffPreview  string `json:"diff_preview,omitempty"`
}

// TeamCacheClearResultPayload reports reclaimed slots and bytes from a runner's teamwork slot pool.
type TeamCacheClearResultPayload struct {
	OK           bool   `json:"ok"`
	RemovedSlots int    `json:"removed_slots"`
	RemovedBytes int64  `json:"removed_bytes"`
	Error        string `json:"error,omitempty"`
}

// TeamBoardOpPayload queries or mutates the shared Teamwork task board on Server.
type TeamBoardOpPayload struct {
	Action            string   `json:"action"` // "create" | "claim" | "update" | "list"
	RootSessionID     string   `json:"root_session_id"`
	TaskID            string   `json:"task_id,omitempty"`
	Title             string   `json:"title,omitempty"`
	Description       string   `json:"description,omitempty"`
	Status            string   `json:"status,omitempty"`
	AssigneeRunnerID  string   `json:"assignee_runner_id,omitempty"`
	AssigneeSessionID string   `json:"assignee_session_id,omitempty"`
	ResultSummary     string   `json:"result_summary,omitempty"`
	DependsOn         []string `json:"depends_on,omitempty"`
}

// TeamBoardResultPayload returns task board state from Server.
type TeamBoardResultPayload struct {
	OK    bool                   `json:"ok"`
	Task  *store.TeamTaskRecord  `json:"task,omitempty"`
	Tasks []store.TeamTaskRecord `json:"tasks,omitempty"`
	Error string                 `json:"error,omitempty"`
}

// TeamMailboxOpPayload sends or reads peer messages in a Teamwork session mailbox.
type TeamMailboxOpPayload struct {
	Action        string `json:"action"` // "send" | "list" | "mark_read"
	RootSessionID string `json:"root_session_id"`
	MailID        string `json:"mail_id,omitempty"`
	FromSessionID string `json:"from_session_id,omitempty"`
	FromRunnerID  string `json:"from_runner_id,omitempty"`
	ToSessionID   string `json:"to_session_id,omitempty"`
	ToRole        string `json:"to_role,omitempty"`
	Subject       string `json:"subject,omitempty"`
	Body          string `json:"body,omitempty"`
	UnreadOnly    bool   `json:"unread_only,omitempty"`
}

// TeamMailboxResultPayload returns mailbox entries from Server.
type TeamMailboxResultPayload struct {
	OK       bool                   `json:"ok"`
	Message  *store.TeamMailRecord  `json:"message,omitempty"`
	Messages []store.TeamMailRecord `json:"messages,omitempty"`
	Error    string                 `json:"error,omitempty"`
}

// TeamSpawnPayload delegates a subagent task from a source Runner to a target Runner via Server.
type TeamSpawnPayload struct {
	TaskID           string        `json:"task_id"`
	ParentSessionID  string        `json:"parent_session_id"`
	ParentToolCallID string        `json:"parent_tool_call_id,omitempty"`
	ParentDepth      int           `json:"parent_depth"`
	SourceRunnerID   string        `json:"source_runner_id"`
	TargetRunnerID   string        `json:"target_runner_id"`
	AgentType        string        `json:"agent_type"`
	Prompt           string        `json:"prompt"`
	Model            string        `json:"model,omitempty"`
	SyncMode         string        `json:"sync_mode,omitempty"`
	SyncSpec         *TeamSyncSpec `json:"sync_spec,omitempty"`
	PreserveCache    *bool         `json:"preserve_cache,omitempty"`
	TargetWorkDir    string        `json:"target_work_dir,omitempty"`
	PermissionMode   string        `json:"permission_mode,omitempty"`
	RunInBackground  bool          `json:"run_in_background"`
	RepoRemoteURL    string        `json:"repo_remote_url,omitempty"`
}

// TeamSpawnAckPayload acknowledges acceptance or rejection of a cross-runner spawn request.
type TeamSpawnAckPayload struct {
	TaskID           string `json:"task_id"`
	ChildSessionID   string `json:"child_session_id,omitempty"`
	EffectiveWorkDir string `json:"effective_work_dir,omitempty"`
	Status           string `json:"status"` // "accepted" | "rejected"
	Error            string `json:"error,omitempty"`
}

// TeamSteerPayload delivers a follow-up or steering message to an active or finished remote subagent.
type TeamSteerPayload struct {
	TaskID         string `json:"task_id"`
	ChildSessionID string `json:"child_session_id,omitempty"`
	TargetRunnerID string `json:"target_runner_id"`
	Message        string `json:"message"`
}

// TeamProgressPayload relays lightweight remote subagent progress back to the source Runner.
type TeamProgressPayload struct {
	TaskID          string `json:"task_id"`
	ParentSessionID string `json:"parent_session_id"`
	ChildSessionID  string `json:"child_session_id,omitempty"`
	TargetRunnerID  string `json:"target_runner_id"`
	Status          string `json:"status"`
	Message         string `json:"message,omitempty"`
}

// TeamResultPayload returns the final result or failure of a cross-runner subagent task.
type TeamResultPayload struct {
	TaskID          string            `json:"task_id"`
	ParentSessionID string            `json:"parent_session_id"`
	ChildSessionID  string            `json:"child_session_id,omitempty"`
	TargetRunnerID  string            `json:"target_runner_id"`
	Status          string            `json:"status"` // "completed" | "failed" | "aborted"
	Output          string            `json:"output,omitempty"`
	Artifacts       []TeamArtifactRef `json:"artifacts,omitempty"`
	PatchRef        *TeamPatchRef     `json:"patch_ref,omitempty"`
	Error           string            `json:"error,omitempty"`
	DurationMS      int64             `json:"duration_ms,omitempty"`
}

// RunnerUpdatePayload instructs a connected Runner to download and install an update.
type RunnerUpdatePayload struct {
	RequestID      string   `json:"request_id"`
	TargetVersion  string   `json:"target_version,omitempty"`
	ExpectedSHA256 string   `json:"expected_sha256,omitempty"`
	DownloadURLs   []string `json:"download_urls,omitempty"`
	Mode           string   `json:"mode"` // "when_idle" | "immediate"
	Force          bool     `json:"force,omitempty"`
}

// RunnerUpdateStatusPayload reports live self-update progress or errors back to Server/UI.
type RunnerUpdateStatusPayload struct {
	RequestID     string `json:"request_id,omitempty"`
	Phase         string `json:"phase"` // "idle" | "draining" | "downloading" | "verifying" | "installing" | "restarting" | "succeeded" | "failed" | "rolled_back"
	ProgressPct   int    `json:"progress_pct,omitempty"`
	TargetVersion string `json:"target_version,omitempty"`
	Message       string `json:"message,omitempty"`
	Error         string `json:"error,omitempty"`
}

// RunnerPermissionPayload instructs a macOS runner to re-check Full Disk Access or open guided grant UI.
type RunnerPermissionPayload struct {
	RequestID string `json:"request_id,omitempty"`
	Action    string `json:"action"` // "check" | "open_settings" | "reveal_app" | "open_guide"
}

// RunnerPermissionResultPayload reports updated permission state and target bundle path from a runner.
type RunnerPermissionResultPayload struct {
	RequestID      string `json:"request_id,omitempty"`
	FullDiskAccess *bool  `json:"full_disk_access,omitempty"`
	AppPath        string `json:"app_path,omitempty"`
	Error          string `json:"error,omitempty"`
}

// RunnerSpeedtestPayload asks a runner to measure link throughput (download = server->runner, upload = runner->server).
type RunnerSpeedtestPayload struct {
	Direction     string `json:"direction"`                // "download" | "upload"
	Payload       string `json:"payload,omitempty"`        // base64/text payload for download (server->runner)
	ResponseBytes int    `json:"response_bytes,omitempty"` // requested payload size for upload (runner->server)
}

// RunnerSpeedtestResultPayload acknowledges a speedtest probe from the runner.
type RunnerSpeedtestResultPayload struct {
	Direction     string `json:"direction"`
	ReceivedBytes int    `json:"received_bytes,omitempty"`
	Payload       string `json:"payload,omitempty"`
}

// RunnerMetricsPayload asks a runner to sample its live resource usage or trigger Go GC.
type RunnerMetricsPayload struct {
	Action string `json:"action,omitempty"` // "" | "sample" | "gc"
}

// RunnerMetricsResultPayload returns live process/host resource usage and active workload counts.
type RunnerMetricsResultPayload struct {
	Metrics        *sysmetrics.Snapshot `json:"metrics,omitempty"`
	ActiveTurns    int                  `json:"active_turns"`
	ActiveSessions int                  `json:"active_sessions"`
	ActivePTYs     int                  `json:"active_ptys"`
	ActiveBrowsers int                  `json:"active_browsers"`
	Draining       bool                 `json:"draining,omitempty"`
	Error          string               `json:"error,omitempty"`
}

// MemoryConfigSync distributes memory automation preferences from Server to Runners.
type MemoryConfigSync struct {
	AutoExtract          bool   `json:"auto_extract"`
	AutoDream            bool   `json:"auto_dream"`
	ArchiveRetentionDays int    `json:"archive_retention_days,omitempty"`
	ProviderID           string `json:"provider_id,omitempty"`
	ModelID              string `json:"model_id,omitempty"`
}

// BrowserConfigSync distributes Browser Use preferences from Server to Runners.
type BrowserConfigSync struct {
	Enabled        bool     `json:"enabled"`
	Mode           string   `json:"mode,omitempty"` // "managed_cdp" | "attach_cdp"
	Headless       bool     `json:"headless"`
	ProfileMode    string   `json:"profile_mode,omitempty"` // "persistent" | "ephemeral"
	AttachURL      string   `json:"attach_url,omitempty"`
	ExecutablePath string   `json:"executable_path,omitempty"`
	DownloadMirror string   `json:"download_mirror,omitempty"`
	AllowedDomains []string `json:"allowed_domains,omitempty"`
	BlockedDomains []string `json:"blocked_domains,omitempty"`
}

// ICEServerConfig describes a STUN/TURN endpoint distributed to WebRTC peers.
type ICEServerConfig struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// DisplayConfigSync distributes Display Streaming (WebRTC) & Computer Use preferences from Server to Runners.
type DisplayConfigSync struct {
	ComputerEnabled      bool              `json:"computer_enabled"`
	BrowserWebRTCEnabled bool              `json:"browser_webrtc_enabled"`
	CodecPreference      string            `json:"codec_preference,omitempty"` // "auto" | "h264" | "h265" | "av1"
	MaxFPS               int               `json:"max_fps,omitempty"`          // 30 | 60
	MaxBitrateKbps       int               `json:"max_bitrate_kbps,omitempty"` // e.g. 6000
	AutoScreenshot       bool              `json:"auto_screenshot"`
	ICEServers           []ICEServerConfig `json:"ice_servers"`
	DownloadMirror       string            `json:"download_mirror,omitempty"`
}

// ComputerConfigSync distributes Computer Use preferences from Server to Runners (legacy mirror).
type ComputerConfigSync struct {
	Enabled        bool   `json:"enabled"`
	Mode           string `json:"mode,omitempty"` // "companion" | "host" | "sandbox"
	MaxLongEdge    int    `json:"max_long_edge,omitempty"`
	AutoScreenshot bool   `json:"auto_screenshot"`
	StreamFPS      int    `json:"stream_fps,omitempty"`
	StreamQuality  int    `json:"stream_quality,omitempty"`
}

// MemorySyncPayload synchronizes memory mutations, delta batches, and utility feedback between Runners, Server, and Web clients.
type MemorySyncPayload struct {
	Action        string               `json:"action"` // "upsert" | "delete" | "delta" | "pull_delta" | "feedback" | "refresh"
	Record        *store.MemoryRecord  `json:"record,omitempty"`
	Records       []store.MemoryRecord `json:"records,omitempty"`
	MemoryID      string               `json:"memory_id,omitempty"`
	MemoryIDs     []string             `json:"memory_ids,omitempty"`
	SupersededID  string               `json:"superseded_id,omitempty"`
	HardDelete    bool                 `json:"hard_delete,omitempty"`
	SinceRevision int64                `json:"since_revision,omitempty"`
	FeedbackKind  string               `json:"feedback_kind,omitempty"` // "exposure" | "hit" | "reinforce" | "anchor_stale"
	StaleReason   string               `json:"stale_reason,omitempty"`
}

// MultimodalConfigSync distributes Image Generation and Classifier (Jev) settings from Server to Runners.
type MultimodalConfigSync struct {
	ImageMode                  string                            `json:"image_mode,omitempty"`
	ImageDriver                string                            `json:"image_driver,omitempty"`
	ImageBaseURL               string                            `json:"image_base_url,omitempty"`
	ImageAPIKey                string                            `json:"image_api_key,omitempty"`
	ImageProviderID            string                            `json:"image_provider_id,omitempty"`
	ImageModelID               string                            `json:"image_model_id,omitempty"`
	ImageProviders             []store.MultimodalProviderProfile `json:"image_providers,omitempty"`
	ActiveImageProviderID      string                            `json:"active_image_provider_id,omitempty"`
	ActiveImageModelID         string                            `json:"active_image_model_id,omitempty"`
	ImageACPAgents             map[string]bool                   `json:"image_acp_agents,omitempty"`
	ClassifierMode             string                            `json:"classifier_mode,omitempty"`
	ClassifierDriver           string                            `json:"classifier_driver,omitempty"`
	ClassifierProviderID       string                            `json:"classifier_provider_id,omitempty"`
	ClassifierModelID          string                            `json:"classifier_model_id,omitempty"`
	ClassifierBaseURL          string                            `json:"classifier_base_url,omitempty"`
	ClassifierAPIKey           string                            `json:"classifier_api_key,omitempty"`
	ClassifierProviders        []store.MultimodalProviderProfile `json:"classifier_providers,omitempty"`
	ActiveClassifierProviderID string                            `json:"active_classifier_provider_id,omitempty"`
	ActiveClassifierModelID    string                            `json:"active_classifier_model_id,omitempty"`
	JevAutoApproveEnabled      bool                              `json:"jev_auto_approve_enabled,omitempty"`
	JevAutoRouterEnabled       bool                              `json:"jev_auto_router_enabled,omitempty"`
}

// WebSearchConfigSync distributes web search backend preferences from Server to Runners.
// Backend "deepseek" resolves the bound provider on the Runner (see DeepSeekSearchPath),
// so no plaintext key is carried here beyond what the provider snapshot already holds.
type WebSearchConfigSync struct {
	Backend            string `json:"backend,omitempty"`              // "auto" | "duckduckgo" | "searxng" | "deepseek"
	SearxURL           string `json:"searx_url,omitempty"`            // SearXNG endpoint for the "searxng" backend
	DeepSeekProviderID string `json:"deepseek_provider_id,omitempty"` // Provider bound to the "deepseek" backend
	DeepSeekSearchPath string `json:"deepseek_search_path,omitempty"` // Path appended to the provider base URL (e.g. "v1/tools/search")
}

// GoalConfigSync carries Goal Mode runtime settings from Server to Runner.
type GoalConfigSync struct {
	MaxRounds                int    `json:"max_rounds,omitempty"`
	MaxTurnsPerRound         int    `json:"max_turns_per_round,omitempty"`
	MaxConsecutiveNoProgress int    `json:"max_consecutive_no_progress,omitempty"`
	VerifierProviderID       string `json:"verifier_provider_id,omitempty"`
	VerifierModelID          string `json:"verifier_model_id,omitempty"`
}

// WorktreeConfigSync carries Git Worktree settings from Server to Runner.
type WorktreeConfigSync struct {
	Enabled                bool     `json:"enabled"`
	BaseDir                string   `json:"base_dir,omitempty"`
	DefaultBaseRefMode     string   `json:"default_base_ref_mode,omitempty"` // "remote_head" | "local_head"
	DefaultBranchMode      string   `json:"default_branch_mode,omitempty"`   // "branch" | "detached"
	BranchPrefix           string   `json:"branch_prefix,omitempty"`         // default "nex/"
	CopyIgnoredFiles       bool     `json:"copy_ignored_files"`
	GlobalIncludePatterns  []string `json:"global_include_patterns,omitempty"`
	RunSetupHooks          bool     `json:"run_setup_hooks"`
	SetupTimeoutSec        int      `json:"setup_timeout_sec,omitempty"`
	AutoCleanupCleanOnExit bool     `json:"auto_cleanup_clean_on_exit"`
	AutoGCEnabled          bool     `json:"auto_gc_enabled"`
	GCMaxCountPerRunner    int      `json:"gc_max_count_per_runner,omitempty"`
	GCIdleHours            int      `json:"gc_idle_hours,omitempty"`
	GCIntervalHours        int      `json:"gc_interval_hours,omitempty"`
}

// WorktreeEventPayload streams worktree lifecycle updates and setup logs from Runner -> Server -> Clients.
type WorktreeEventPayload struct {
	Kind       string                `json:"kind"` // "created" | "updated" | "removed" | "setup_log"
	WorktreeID string                `json:"worktree_id"`
	RunnerID   string                `json:"runner_id,omitempty"`
	Worktree   *store.WorktreeRecord `json:"worktree,omitempty"`
	Chunk      string                `json:"chunk,omitempty"`
	SetupState string                `json:"setup_status,omitempty"`
}

// TurnLimitsConfigSync carries per-mode max-turn limits from Server to Runner.
// 0 means unlimited for ChatMaxTurns / SubagentMaxTurns / CronMaxTurns.
type TurnLimitsConfigSync struct {
	ChatMaxTurns     int `json:"chat_max_turns"`
	SubagentMaxTurns int `json:"subagent_max_turns"`
	CronMaxTurns     int `json:"cron_max_turns"`
}

// PluginWorkflowSync describes a workflow definition delivered from a unified plugin bundle.
type PluginWorkflowSync struct {
	Name           string `json:"name"`
	Title          string `json:"title,omitempty"`
	Description    string `json:"description,omitempty"`
	Kind           string `json:"kind"` // "prompt" | "code"
	Body           string `json:"body"`
	ThinkingEffort string `json:"thinking_effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}

// PluginSkillSync describes a skill definition delivered from a unified plugin bundle.
type PluginSkillSync struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ContentMD   string `json:"content_md"`
}

// PluginBundleSync carries unified plugin state, compiled runner scripts, and assets to a Runner.
// PluginServerToolSync carries a Server-executed plugin tool schema to Runners.
type PluginServerToolSync struct {
	CanonicalName string          `json:"canonical_name"`
	PluginID      string          `json:"plugin_id"`
	ToolName      string          `json:"tool_name"`
	Description   string          `json:"description"`
	InputSchema   json.RawMessage `json:"input_schema"`
	ReadOnly      bool            `json:"read_only,omitempty"`
	TimeoutMS     int             `json:"timeout_ms,omitempty"`
	Keywords      string          `json:"keywords,omitempty"`
}

// PluginToolExecPayload asks nex-server to invoke a Server-executed plugin tool on behalf of a Runner session.
type PluginToolExecPayload struct {
	PluginID      string          `json:"plugin_id"`
	ToolName      string          `json:"tool_name"`
	CanonicalName string          `json:"canonical_name,omitempty"`
	SessionID     string          `json:"session_id"`
	ExternalKey   string          `json:"external_key,omitempty"`
	RunnerID      string          `json:"runner_id"`
	WorkspacePath string          `json:"workspace_path,omitempty"`
	Arguments     json.RawMessage `json:"arguments"`
	TimeoutMS     int             `json:"timeout_ms,omitempty"`
}

// PluginToolResultPayload carries the result of a Server-executed plugin tool back to the Runner.
type PluginToolResultPayload struct {
	Output  string `json:"output"`
	IsError bool   `json:"is_error,omitempty"`
}

type PluginBundleSync struct {
	ID           string                 `json:"id"`
	Name         string                 `json:"name"`
	Version      string                 `json:"version"`
	Runtime      string                 `json:"runtime"`
	Builtin      bool                   `json:"builtin,omitempty"`
	Provides     []string               `json:"provides,omitempty"`
	Permissions  []string               `json:"permissions,omitempty"`
	Enabled      bool                   `json:"enabled"`
	Config       map[string]any         `json:"config,omitempty"`
	RunnerJS     string                 `json:"runner_js,omitempty"`
	RunnerJSHash string                 `json:"runner_js_hash,omitempty"`
	Workflows    []PluginWorkflowSync   `json:"workflows,omitempty"`
	Skills       []PluginSkillSync      `json:"skills,omitempty"`
	ServerTools  []PluginServerToolSync `json:"server_tools,omitempty"`
}

// ConfigSnapshot carries centralized configuration down to an autonomous Runner.
type ConfigSnapshot struct {
	ConfigRev            int64                                `json:"config_rev"`
	ServerBaseURL        string                               `json:"server_base_url,omitempty"`
	ACPAgents            []acp.Config                         `json:"acp_agents"`
	// ACPAvailability maps runner_id -> enabled ACP agent ids so every Runner knows which
	// ACP agents can be delegated to and on which Runner (ACP agents are per-machine).
	ACPAvailability       map[string][]string    `json:"acp_availability,omitempty"`
	ACPAvailabilitySynced bool                   `json:"acp_availability_synced,omitempty"`
	Providers             []store.ProviderRecord `json:"providers,omitempty"`
	Models                []ai.ModelMeta         `json:"models,omitempty"`
	AgentProfiles         []store.AgentProfile   `json:"agent_profiles,omitempty"`
	AgentProfilesSynced   bool                   `json:"agent_profiles_synced,omitempty"`
	Skills               []store.SkillRecord                  `json:"skills,omitempty"`
	SkillsSynced         bool                                 `json:"skills_synced,omitempty"`
	SkillVisibilityRules map[string]store.SkillVisibilityRule `json:"skill_visibility_rules"`
	Plugins              []store.PluginRecord                 `json:"plugins,omitempty"`
	PluginsSynced        bool                                 `json:"plugins_synced,omitempty"`
	PluginBundles        []PluginBundleSync                   `json:"plugin_bundles,omitempty"`
	PluginBundlesSynced  bool                                 `json:"plugin_bundles_synced,omitempty"`
	Workflows            []store.WorkflowRecord               `json:"workflows,omitempty"`
	MCPServers           []store.MCPServerRecord              `json:"mcp_servers,omitempty"`
	MCPVisibilityRules   map[string]store.MCPVisibilityRule   `json:"mcp_visibility_rules,omitempty"`
	MCPVisibilitySynced  bool                                 `json:"mcp_visibility_synced,omitempty"`
	CronJobs             []store.CronJobRecord                `json:"cron_jobs,omitempty"`
	CronJobsSynced       bool                                 `json:"cron_jobs_synced,omitempty"`
	Credentials          []store.CredentialRecord             `json:"credentials,omitempty"`
	CredentialsSynced    bool                                 `json:"credentials_synced,omitempty"`
	Memories             []store.MemoryRecord                 `json:"memories,omitempty"`
	MemoriesSynced       bool                                 `json:"memories_synced,omitempty"`
	MemorySettings       *MemoryConfigSync                    `json:"memory_settings,omitempty"`
	BrowserSettings      *BrowserConfigSync                   `json:"browser_settings,omitempty"`
	DisplaySettings      *DisplayConfigSync                   `json:"display_settings,omitempty"`
	ComputerSettings     *ComputerConfigSync                  `json:"computer_settings,omitempty"`
	MultimodalSettings   *MultimodalConfigSync                `json:"multimodal_settings,omitempty"`
	WebSearchSettings    *WebSearchConfigSync                 `json:"web_search_settings,omitempty"`
	GoalSettings         *GoalConfigSync                      `json:"goal_settings,omitempty"`
	WorktreeSettings     *WorktreeConfigSync                  `json:"worktree_settings,omitempty"`
	TurnLimits           *TurnLimitsConfigSync                `json:"turn_limits,omitempty"`
	GlobalInstructions   *string                              `json:"global_instructions,omitempty"`
	ProviderOrder        []string                             `json:"provider_order,omitempty"`
	ModelOrder           map[string][]string                  `json:"model_order,omitempty"`
	ModelOrderSynced     bool                                 `json:"model_order_synced,omitempty"`
}

// RunnerWelcomePayload acknowledges Runner registration and optionally pushes updated config.
type RunnerWelcomePayload struct {
	RunnerID           string          `json:"runner_id"`
	Snapshot           *ConfigSnapshot `json:"snapshot,omitempty"`
	ServerVersion      string          `json:"server_version,omitempty"`
	MinProtocolVersion int             `json:"min_protocol_version,omitempty"`
	UpdateStatus       string          `json:"update_status,omitempty"` // "up_to_date" | "update_available" | "update_required"
	UpdateReason       string          `json:"update_reason,omitempty"`
	TargetVersion      string          `json:"target_version,omitempty"`
	TargetBuildSHA     string          `json:"target_build_sha,omitempty"`
	TargetSHA256       string          `json:"target_sha256,omitempty"`
	DownloadURLs       []string        `json:"download_urls,omitempty"`
	AutoUpdateAllowed  bool            `json:"auto_update_allowed,omitempty"`
	Incompatible       bool            `json:"incompatible,omitempty"`
}

// ClientSubscribePayload subscribes a UI client to session events starting after LastSeenSeq.
type ClientSubscribePayload struct {
	SessionID   string `json:"session_id"`
	LastSeenSeq uint64 `json:"last_seen_seq"`
}

// ClientUnsubscribePayload stops pushing a session's events to a UI client.
type ClientUnsubscribePayload struct {
	SessionID string `json:"session_id"`
}

// SessionConfigPayload updates the next turn without changing the active loop.
type SessionConfigPayload struct {
	SessionID      string `json:"session_id,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}

// BackgroundTaskInfo describes an active or terminal detached background command or subagent.
type BackgroundTaskInfo struct {
	TaskID    string `json:"task_id"`
	Kind      string `json:"kind"` // "local_bash" | "local_agent"
	Title     string `json:"title"`
	Status    string `json:"status"` // "running" | "completed" | "failed" | "killed"
	StartedAt int64  `json:"started_at"`
	ExitCode  int    `json:"exit_code,omitempty"`
	StoppedBy string `json:"stopped_by,omitempty"`
}

// BgTaskStopPayload stops a specific detached background task or subagent belonging to SessionID.
type BgTaskStopPayload struct {
	SessionID string `json:"session_id"`
	TaskID    string `json:"task_id"`
}

// PromptPayload starts or continues a conversation on a target Runner.
type PromptPayload struct {
	SessionID         string            `json:"session_id"`
	RunnerID          string            `json:"runner_id"`
	PromptID          string            `json:"prompt_id,omitempty"`
	WorkspacePath     string            `json:"workspace_path,omitempty"`
	WorktreeID        string            `json:"worktree_id,omitempty"`
	ProjectPath       string            `json:"project_path,omitempty"`
	AgentProfileSlug  string            `json:"agent_profile_slug,omitempty"`
	ProviderID        string            `json:"provider_id,omitempty"`
	ModelID           string            `json:"model_id,omitempty"`
	ThinkingEffort    ai.ThinkingEffort `json:"thinking_effort,omitempty"`
	PermissionMode    string            `json:"permission_mode,omitempty"`
	ACPMode           string            `json:"acp_mode,omitempty"`
	SourcePluginID    string            `json:"source_plugin_id,omitempty"`
	ExternalKey       string            `json:"external_key,omitempty"`
	CronCredentialIDs []string          `json:"cron_credential_ids,omitempty"`
	Text              string            `json:"text"`
	Images            []ai.ContentBlock `json:"images,omitempty"`
	ResumeGoalID      string            `json:"resume_goal_id,omitempty"`
	ResumeObjective   string            `json:"resume_objective,omitempty"`
	ResetGoalRounds   bool              `json:"reset_goal_rounds,omitempty"`
}

// SessionUpdatedPayload notifies Server / Clients that a session's metadata (e.g. worktree binding) changed live.
type SessionUpdatedPayload struct {
	SessionID     string `json:"session_id"`
	RunnerID      string `json:"runner_id,omitempty"`
	WorkspacePath string `json:"workspace_path,omitempty"`
	WorktreeID    string `json:"worktree_id"`
	ProjectPath   string `json:"project_path,omitempty"`
}

// PromptAckPayload confirms that a Runner received a session.prompt frame (sent before execution).
type PromptAckPayload struct {
	SessionID string `json:"session_id"`
}

// CredentialLocalSetPayload writes or clears a runner-local encrypted credential value directly on a target Runner.
type CredentialLocalSetPayload struct {
	CredentialID string            `json:"credential_id"`
	Values       map[string]string `json:"values"` // envKey -> plaintext (empty string deletes key)
}

// CredentialLocalSetResult acknowledges a runner-local credential write with masked hints.
type CredentialLocalSetResult struct {
	OK    bool              `json:"ok"`
	Hints map[string]string `json:"hints,omitempty"`
	Error string            `json:"error,omitempty"`
}

// CredentialProbePayload asks a target Runner to run a read-only probe command with resolved credential env.
type CredentialProbePayload struct {
	CredentialID  string `json:"credential_id"`
	WorkspacePath string `json:"workspace_path,omitempty"`
	Command       string `json:"command"`
}

// CredentialProbeResult returns the redacted result of a credential probe command.
type CredentialProbeResult struct {
	OK        bool   `json:"ok"`
	ExitCode  int    `json:"exit_code"`
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
	LatencyMs int64  `json:"latency_ms"`
}

// SessionForkSyncPayload mirrors a server-forked session and its event snapshot into a Runner's local SQLite.
// For large histories, Server may split Events into multiple frames with ChunkTotal > 1;
// ChunkIndex == 0 replaces local events while subsequent chunks append in sequence order.
type SessionForkSyncPayload struct {
	Session         store.SessionRecord  `json:"session"`
	Events          []store.SessionEvent `json:"events"`
	SourceSessionID string               `json:"source_session_id,omitempty"`
	ForkAtTip       bool                 `json:"fork_at_tip,omitempty"`
	ChunkIndex      int                  `json:"chunk_index,omitempty"`
	ChunkTotal      int                  `json:"chunk_total,omitempty"`
}

// ApprovalResolvePayload resolves a pending interactive tool approval request.
type ApprovalResolvePayload struct {
	ApprovalID     string `json:"approval_id"`
	Approved       bool   `json:"approved"`
	Reason         string `json:"reason,omitempty"`
	ChildSessionID string `json:"child_session_id,omitempty"`
	TargetRunnerID string `json:"target_runner_id,omitempty"`
	// SwitchToFullAccess is set by the approval dialog's "allow and switch to full access"
	// button: approve this call and let the in-flight run continue without further prompts.
	// A composer switch never sets it — that one only applies to the next prompt or steer.
	SwitchToFullAccess bool `json:"switch_to_full_access,omitempty"`
	ApproveDirectory   bool `json:"approve_directory,omitempty"`
	ApproveScope       bool `json:"approve_scope,omitempty"`
}

// UIPromptOption represents a structured selectable option with bold label and muted description.
type UIPromptOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// UIPromptQuestion represents one question page in a multi-question interactive prompt card.
type UIPromptQuestion struct {
	ID           string           `json:"id,omitempty"`
	Header       string           `json:"header,omitempty"`
	Question     string           `json:"question"`
	Message      string           `json:"message,omitempty"`
	Kind         string           `json:"kind,omitempty"` // "select" | "confirm" | "input"
	Options      []UIPromptOption `json:"options,omitempty"`
	MultiSelect  bool             `json:"multi_select,omitempty"`
	AllowCustom  *bool            `json:"allow_custom,omitempty"`
	Placeholder  string           `json:"placeholder,omitempty"`
	DefaultValue string           `json:"default_value,omitempty"`
}

// UIPromptRequestPayload represents a remote declarative ctx.ui prompt from a headless Runner plugin.
type UIPromptRequestPayload struct {
	RequestID    string             `json:"request_id"`
	Kind         string             `json:"kind"` // "select" | "confirm" | "input"
	Header       string             `json:"header,omitempty"`
	Title        string             `json:"title"`
	Message      string             `json:"message,omitempty"`
	Placeholder  string             `json:"placeholder,omitempty"`
	Options      []string           `json:"options,omitempty"`
	OptionItems  []UIPromptOption   `json:"option_items,omitempty"`
	MultiSelect  bool               `json:"multi_select,omitempty"`
	AllowCustom  *bool              `json:"allow_custom,omitempty"`
	Questions    []UIPromptQuestion `json:"questions,omitempty"`
	Password     bool               `json:"password,omitempty"`
	DefaultValue string             `json:"default_value,omitempty"`
}

// UIResolvePayload returns the user's response to a remote ctx.ui prompt.
type UIResolvePayload struct {
	RequestID      string `json:"request_id"`
	Canceled       bool   `json:"canceled,omitempty"`
	Confirmed      bool   `json:"confirmed,omitempty"`
	Value          string `json:"value,omitempty"`
	ChildSessionID string `json:"child_session_id,omitempty"`
	TargetRunnerID string `json:"target_runner_id,omitempty"`
}

// ClientNotificationPayload broadcasts user-facing alert triggers (task completion,
// questions, approvals, plan review, browser handoff) to all connected Web/Desktop/Mobile clients.
type ClientNotificationPayload struct {
	SessionID    string `json:"session_id"`
	RunnerID     string `json:"runner_id,omitempty"`
	Kind         string `json:"kind"` // "task_completed" | "question" | "approval" | "plan_approval" | "browser_handoff"
	SessionTitle string `json:"session_title,omitempty"`
	Title        string `json:"title,omitempty"`
	Body         string `json:"body,omitempty"`
	ToolName     string `json:"tool_name,omitempty"`
	RequestID    string `json:"request_id,omitempty"`
}

// BlobFetchPayload asks a Runner to upload a CAS Trace/Prompt blob on demand.
type BlobFetchPayload struct {
	Hash string `json:"hash"`
}

// BlobDataPayload carries uncompressed CAS blob bytes + MIME from Runner to Server.
type BlobDataPayload struct {
	Hash  string `json:"hash"`
	Mime  string `json:"mime"`
	Data  []byte `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

// MCPRemoteCallPayload routes a server-hosted or cross-runner MCP tool call from Runner's goja Code Mode to Server
// (Runner -> Server), and from Server to the runner that has the MCP installed (Server -> Runner relay).
type MCPRemoteCallPayload struct {
	Namespace string          `json:"namespace"`
	ToolName  string          `json:"tool_name"`
	Arguments json.RawMessage `json:"arguments"`
}

// MCPRemoteResultPayload returns the result of a server-hosted MCP call back to the Runner.
type MCPRemoteResultPayload struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// SkillsDiscoverPayload asks a Runner to scan its user & workspace skill directories.
type SkillsDiscoverPayload struct {
	WorkspacePath string `json:"workspace_path,omitempty"`
}

// SkillsExternalDiscoverPayload asks a Runner to scan external agent skill directories
// (Claude, Codex, Pi, .agents, Cursor, Gemini, OpenCode).
type SkillsExternalDiscoverPayload struct {
	WorkspacePath string `json:"workspace_path,omitempty"`
}

// SkillImportItemPayload identifies one external skill to copy into Nex.
type SkillImportItemPayload struct {
	SourcePath string `json:"source_path"`
	TargetName string `json:"target_name,omitempty"`
}

// SkillsImportPayload asks a Runner to copy selected external agent skills into
// ~/.nex/skills (global) or <workspace>/.nex/skills (workspace).
type SkillsImportPayload struct {
	TargetScope   string                   `json:"target_scope"` // "global" | "workspace"
	WorkspacePath string                   `json:"workspace_path,omitempty"`
	Overwrite     bool                     `json:"overwrite,omitempty"`
	Items         []SkillImportItemPayload `json:"items"`
}

// ExternalSessionsDiscoverPayload asks a Runner to scan local Claude, Codex, and Pi session logs.
type ExternalSessionsDiscoverPayload struct {
	Source        string `json:"source,omitempty"` // "" | "all" | "claude" | "codex" | "pi"
	WorkspacePath string `json:"workspace_path,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// ExternalSessionReadPayload asks a Runner to read and convert one external agent session file.
type ExternalSessionReadPayload struct {
	Source   string `json:"source,omitempty"`
	FilePath string `json:"file_path"`
}

// MCPDiscoverPayload asks a Runner to scan its workspace (.mcp.json) and user (~/.nex/mcp.json) MCP configs.
type MCPDiscoverPayload struct {
	WorkspacePath string `json:"workspace_path,omitempty"`
}

// MCPProbePayload asks a Runner to test-connect a runner_local MCP server and return discovered tools.
type MCPProbePayload struct {
	Server store.MCPServerRecord `json:"server"`
}

// CronRunNowPayload asks a Runner to immediately trigger a cron job for testing/manual execution.
type CronRunNowPayload struct {
	Job store.CronJobRecord `json:"job"`
}

// CronManagePayload is sent from a Runner (via the schedule_task tool) to the Server to create/update/list/delete/run cron jobs.
type CronManagePayload struct {
	Action string              `json:"action"` // "create" | "update" | "list" | "delete" | "run_now"
	JobID  string              `json:"job_id,omitempty"`
	Job    store.CronJobRecord `json:"job,omitempty"`
}

// OutboxAckPayload confirms persistence of Runner outbox event IDs / sequences on Server.
type OutboxAckPayload struct {
	OutboxID  int64  `json:"outbox_id,omitempty"`
	SessionID string `json:"session_id"`
	AckSeq    uint64 `json:"ack_seq"`
}

// SessionRewindPayload asks a Runner to list file checkpoints or rewind modified files prior to BeforeSeq.
type SessionRewindPayload struct {
	Action    string `json:"action"` // "list" | "rewind"
	SessionID string `json:"session_id"`
	BeforeSeq uint64 `json:"before_seq,omitempty"`
}

// StorageOptimizeReplyPayload returns the lossless cleanup summary from a Runner.
type StorageOptimizeReplyPayload struct {
	Result *store.StorageOptimizeResult `json:"result,omitempty"`
	Error  string                       `json:"error,omitempty"`
}

// ACPImageData carries one base64-encoded raster image over ACP image RPC.
type ACPImageData struct {
	DataB64  string `json:"data_b64"`
	MimeType string `json:"mime_type"`
}

// ACPImageGenPayload requests a one-shot image generation or edit on an ACP agent.
type ACPImageGenPayload struct {
	AgentID     string         `json:"agent_id"`
	Prompt      string         `json:"prompt"`
	RefImages   []ACPImageData `json:"ref_images,omitempty"`
	Size        string         `json:"size,omitempty"`
	AspectRatio string         `json:"aspect_ratio,omitempty"`
	Quality     string         `json:"quality,omitempty"`
	Count       int            `json:"count,omitempty"`
}

// ACPImageGenResult returns images generated by an ACP agent over Runner RPC.
type ACPImageGenResult struct {
	Images []ACPImageData `json:"images,omitempty"`
	Notes  []string       `json:"notes,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// --- Binary Fast-Path Frame for libghostty Remote PTY ---
// Wire format: [1 byte OpCode][16 bytes ASCII/UUID Prefix or padded PTY ID (36 bytes fixed)][Raw Terminal Bytes]

const (
	PTYBinaryStdin           byte = 0x01
	PTYBinaryStdout          byte = 0x02
	BrowserBinaryScreencast  byte = 0x10
	ComputerBinaryScreencast byte = 0x11
	PTYIDHeaderLen                = 36
)

// EncodePTYBinaryFrame packs a zero-base64 binary WebSocket frame for low-latency terminal I/O.
func EncodePTYBinaryFrame(op byte, ptyID string, data []byte) []byte {
	buf := make([]byte, 1+PTYIDHeaderLen+len(data))
	buf[0] = op
	copy(buf[1:1+PTYIDHeaderLen], ptyID)
	copy(buf[1+PTYIDHeaderLen:], data)
	return buf
}

// EncodeBrowserBinaryFrame packs a zero-base64 binary Screencast JPEG frame using the shared fast-path framing.
func EncodeBrowserBinaryFrame(tabID string, frameData []byte) []byte {
	return EncodePTYBinaryFrame(BrowserBinaryScreencast, tabID, frameData)
}

// EncodeComputerBinaryFrame packs a zero-base64 binary desktop frame (screen or display stream) for Remote Computer Use.
func EncodeComputerBinaryFrame(streamID string, frameData []byte) []byte {
	return EncodePTYBinaryFrame(ComputerBinaryScreencast, streamID, frameData)
}

// DecodePTYBinaryFrame unpacks op, ptyID, and raw terminal bytes from a binary WebSocket frame.
func DecodePTYBinaryFrame(frame []byte) (op byte, ptyID string, data []byte, err error) {
	if len(frame) < 1+PTYIDHeaderLen {
		return 0, "", nil, errors.New("protocol: binary PTY frame too short")
	}
	op = frame[0]
	idSlice := frame[1 : 1+PTYIDHeaderLen]
	end := len(idSlice)
	for end > 0 && idSlice[end-1] == 0 {
		end--
	}
	ptyID = string(idSlice[:end])
	data = frame[1+PTYIDHeaderLen:]
	return op, ptyID, data, nil
}

// PluginCatalogFetchReq asks a connected Runner to inspect a local plugin catalog path or directory.
type PluginCatalogFetchReq struct {
	Path        string `json:"path"`
	KnownSHA256 string `json:"known_sha256,omitempty"`
}

// PluginCatalogScannedItem represents one plugin discovered by scanning a directory on a Runner.
type PluginCatalogScannedItem struct {
	ManifestJSON json.RawMessage `json:"manifest_json"`
	Path         string          `json:"path"`
	Filename     string          `json:"filename,omitempty"`
	SHA256       string          `json:"sha256,omitempty"`
}

// PluginCatalogFetchResp returns either a 304-like NotModified marker, raw catalog.json bytes, or scanned plugin entries.
type PluginCatalogFetchResp struct {
	NotModified bool                       `json:"not_modified,omitempty"`
	ContentHash string                     `json:"content_hash,omitempty"`
	Mode        string                     `json:"mode,omitempty"` // "catalog_json" | "dir_scan"
	BaseDir     string                     `json:"base_dir,omitempty"`
	CatalogJSON json.RawMessage            `json:"catalog_json,omitempty"`
	Scanned     []PluginCatalogScannedItem `json:"scanned,omitempty"`
	Error       string                     `json:"error,omitempty"`
}

// PluginBundleFetchReq asks a connected Runner to read (or zip) a plugin bundle inside RootPath.
type PluginBundleFetchReq struct {
	Path     string `json:"path"`
	RootPath string `json:"root_path"`
}

// PluginBundleFetchResp returns base64-encoded .nexapp zip bytes and its SHA-256 digest.
type PluginBundleFetchResp struct {
	Filename   string `json:"filename,omitempty"`
	ArchiveB64 string `json:"archive_b64,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Error      string `json:"error,omitempty"`
}
