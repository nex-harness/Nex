package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/ai"
	_ "modernc.org/sqlite"
)

// Store manages main.db (hot), archive.db (cold), and content-addressable Zstd blobs.
type Store struct {
	dataDir       string
	mainPath      string
	archivePath   string
	blobsDir      string
	mainDB        *sql.DB
	readDBMu      sync.RWMutex
	mainReadDB    *sql.DB
	archiveDB     *sql.DB
	vaultKey      []byte
	mu            sync.Mutex
	sessionMaxSeq map[string]uint64

	vacuumMu      sync.Mutex
	vacuumMain    bool
	vacuumArchive bool
	vacuumClosed  bool
	vacuumCh      chan struct{}
	vacuumStop    chan struct{}
	vacuumWG      sync.WaitGroup
}

// Open initializes the dual-SQLite + CAS blob store inside dataDir with 0700/0600 permissions.
func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: mkdir dataDir: %w", err)
	}
	blobsDir := filepath.Join(dataDir, "blobs")
	if err := os.MkdirAll(blobsDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: mkdir blobsDir: %w", err)
	}

	mainPath := filepath.Join(dataDir, "main.db")
	archivePath := filepath.Join(dataDir, "archive.db")

	mainDB, err := openSQLite(mainPath, mainSchemaSQL)
	if err != nil {
		return nil, fmt.Errorf("store: init main.db: %w", err)
	}
	archiveDB, err := openSQLite(archivePath, archiveSchemaSQL)
	if err != nil {
		_ = mainDB.Close()
		return nil, fmt.Errorf("store: init archive.db: %w", err)
	}

	_ = os.Chmod(mainPath, 0o600)
	_ = os.Chmod(archivePath, 0o600)

	applyMigrations(mainDB, archiveDB)

	mainReadDB, err := openSQLiteReadOnly(mainPath)
	if err != nil {
		_ = mainDB.Close()
		_ = archiveDB.Close()
		return nil, fmt.Errorf("store: init main.db read pool: %w", err)
	}

	vaultKey, err := loadOrCreateVaultKey(dataDir)
	if err != nil {
		_ = mainReadDB.Close()
		_ = mainDB.Close()
		_ = archiveDB.Close()
		return nil, err
	}

	st := &Store{
		dataDir:       dataDir,
		mainPath:      mainPath,
		archivePath:   archivePath,
		blobsDir:      blobsDir,
		mainDB:        mainDB,
		mainReadDB:    mainReadDB,
		archiveDB:     archiveDB,
		vaultKey:      vaultKey,
		sessionMaxSeq: make(map[string]uint64),
		vacuumCh:      make(chan struct{}, 1),
		vacuumStop:    make(chan struct{}),
	}
	st.startVacuumWorker()
	return st, nil
}

func applyMigrations(mainDB, archiveDB *sql.DB) {
	// Compact any legacy per-token transient delta rows so historical sessions open instantaneously.
	_, _ = mainDB.Exec(`DELETE FROM session_events WHERE event_type IN ('message_update', 'tool_execution_update')`)
	// Idempotent migrations for custom per-model reasoning levels and wire effort maps
	_, _ = mainDB.Exec(`ALTER TABLE models ADD COLUMN reasoning_levels_json TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE models ADD COLUMN reasoning_map_json TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE models ADD COLUMN auto_compact_threshold_pct INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE models ADD COLUMN pricing_tiers_json TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE providers ADD COLUMN allowed_runners_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = mainDB.Exec(`ALTER TABLE ssh_targets ADD COLUMN relay_url TEXT NOT NULL DEFAULT ''`)
	// Idempotent migrations for MCP exposure, headers, workspace scope/overrides, and probe diagnostics
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN description TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN headers_json TEXT NOT NULL DEFAULT '{}'`)
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN exposure TEXT NOT NULL DEFAULT 'codemode'`)
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN workspace_path TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN workspace_overrides_json TEXT NOT NULL DEFAULT '{}'`)
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN last_status TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN last_checked_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE mcp_servers ADD COLUMN share_remote INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE sessions ADD COLUMN thinking_effort TEXT NOT NULL DEFAULT ''`)
	_, _ = archiveDB.Exec(`ALTER TABLE sessions ADD COLUMN thinking_effort TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE sessions ADD COLUMN acp_mode TEXT NOT NULL DEFAULT ''`)
	_, _ = archiveDB.Exec(`ALTER TABLE sessions ADD COLUMN acp_mode TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE sessions ADD COLUMN worktree_id TEXT NOT NULL DEFAULT ''`)
	_, _ = archiveDB.Exec(`ALTER TABLE sessions ADD COLUMN worktree_id TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE sessions ADD COLUMN project_path TEXT NOT NULL DEFAULT ''`)
	_, _ = archiveDB.Exec(`ALTER TABLE sessions ADD COLUMN project_path TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE sessions ADD COLUMN source_plugin_id TEXT NOT NULL DEFAULT ''`)
	_, _ = archiveDB.Exec(`ALTER TABLE sessions ADD COLUMN source_plugin_id TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE sessions ADD COLUMN external_key TEXT NOT NULL DEFAULT ''`)
	_, _ = archiveDB.Exec(`ALTER TABLE sessions ADD COLUMN external_key TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE sessions ADD COLUMN sidebar_visibility TEXT NOT NULL DEFAULT 'default'`)
	_, _ = archiveDB.Exec(`ALTER TABLE sessions ADD COLUMN sidebar_visibility TEXT NOT NULL DEFAULT 'default'`)
	_, _ = mainDB.Exec(`CREATE INDEX IF NOT EXISTS idx_sessions_worktree ON sessions(worktree_id)`)
	_, _ = mainDB.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_plugin_extkey ON sessions(source_plugin_id, external_key) WHERE source_plugin_id != '' AND external_key != ''`)
	_, _ = mainDB.Exec(`ALTER TABLE cron_jobs ADD COLUMN credential_ids_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = mainDB.Exec(`ALTER TABLE cron_jobs ADD COLUMN provider_id TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE cron_jobs ADD COLUMN model_id TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE cron_jobs ADD COLUMN thinking_effort TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE cron_jobs ADD COLUMN source_plugin_id TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE cron_jobs ADD COLUMN target_session_id TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE cron_jobs ADD COLUMN agent_profile_slug TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE ssh_targets ADD COLUMN use_relay INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE ssh_targets ADD COLUMN relay_url TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE ssh_targets ADD COLUMN connection_mode TEXT NOT NULL DEFAULT 'runner_to_server'`)
	_, _ = mainDB.Exec(`ALTER TABLE ssh_targets ADD COLUMN runner_listen_port INTEGER NOT NULL DEFAULT 18090`)
	_, _ = mainDB.Exec(`ALTER TABLE ssh_targets ADD COLUMN dial_host_override TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`UPDATE ssh_targets SET connection_mode = 'relay' WHERE (connection_mode = '' OR connection_mode = 'runner_to_server') AND (use_relay != 0 OR relay_url != '')`)
	_, _ = mainDB.Exec(`ALTER TABLE runners ADD COLUMN name_customized INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE runners ADD COLUMN auto_update INTEGER NOT NULL DEFAULT 1`)
	_, _ = mainDB.Exec(`ALTER TABLE runners ADD COLUMN update_mode TEXT NOT NULL DEFAULT 'self_update'`)
	_, _ = mainDB.Exec(`ALTER TABLE runners ADD COLUMN color TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE runners ADD COLUMN description TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE runners ADD COLUMN delegation_policy TEXT NOT NULL DEFAULT 'allow'`)
	_, _ = mainDB.Exec(`ALTER TABLE app_plugins ADD COLUMN builtin INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE app_plugins ADD COLUMN targets_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = mainDB.Exec(`ALTER TABLE app_plugins ADD COLUMN provides_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = mainDB.Exec(`ALTER TABLE app_plugins ADD COLUMN scope TEXT NOT NULL DEFAULT 'global'`)
	_, _ = mainDB.Exec(`ALTER TABLE app_plugins ADD COLUMN allowed_runners_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = mainDB.Exec(`ALTER TABLE providers ADD COLUMN extra_headers_json TEXT NOT NULL DEFAULT '{}'`)
	_, _ = mainDB.Exec(`ALTER TABLE providers ADD COLUMN proxy_url TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE providers ADD COLUMN plugin_id TEXT NOT NULL DEFAULT ''`)

	// Memory v2 lifecycle, aging, project_key, FTS5, and incremental sync migrations
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN project_key TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN status TEXT NOT NULL DEFAULT 'active'`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN source TEXT NOT NULL DEFAULT 'user'`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN source_session_id TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN anchors_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN ttl_expires_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN exposure_count INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN hit_count INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN reinforce_count INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN last_hit_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN last_reinforced_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN last_verified_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN superseded_by TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN stale_reason TEXT NOT NULL DEFAULT ''`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN revision INTEGER NOT NULL DEFAULT 1`)
	_, _ = mainDB.Exec(`ALTER TABLE memories ADD COLUMN deleted_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = mainDB.Exec(`CREATE INDEX IF NOT EXISTS idx_memories_scope_proj_status ON memories(scope, project_key, status, pinned DESC, updated_at DESC)`)
	_, _ = mainDB.Exec(`CREATE INDEX IF NOT EXISTS idx_memories_revision ON memories(revision)`)
	_, _ = archiveDB.Exec(`CREATE INDEX IF NOT EXISTS idx_arch_telemetry_session ON turn_telemetry(session_id, turn_idx)`)
	backfillLegacyMemories(mainDB)
}

func openSQLite(path, ddl string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=auto_vacuum(INCREMENTAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)", filepath.ToSlash(path))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single connection pool avoids SQLITE_BUSY write contention across concurrent goroutines.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(ddl); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func openSQLiteReadOnly(path string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-8000)", filepath.ToSlash(path))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	return db, nil
}

// readDB returns the WAL concurrent read pool for main.db (falling back to mainDB if closed/reopening).
func (s *Store) readDB() *sql.DB {
	s.readDBMu.RLock()
	rdb := s.mainReadDB
	s.readDBMu.RUnlock()
	if rdb != nil {
		return rdb
	}
	return s.mainDB
}

func (s *Store) closeMainReadDB() {
	s.readDBMu.Lock()
	rdb := s.mainReadDB
	s.mainReadDB = nil
	s.readDBMu.Unlock()
	if rdb != nil {
		_ = rdb.Close()
	}
}

func (s *Store) reopenMainReadDB() {
	rdb, err := openSQLiteReadOnly(s.mainPath)
	if err != nil {
		return
	}
	s.readDBMu.Lock()
	old := s.mainReadDB
	s.mainReadDB = rdb
	s.readDBMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

func (s *Store) startVacuumWorker() {
	s.vacuumWG.Add(1)
	go func() {
		defer s.vacuumWG.Done()
		const debounce = 1500 * time.Millisecond
		for {
			select {
			case <-s.vacuumStop:
				return
			case <-s.vacuumCh:
			}
			timer := time.NewTimer(debounce)
			select {
			case <-s.vacuumStop:
				timer.Stop()
				return
			case <-timer.C:
			}
			s.vacuumMu.Lock()
			doMain := s.vacuumMain
			doArch := s.vacuumArchive
			closed := s.vacuumClosed
			s.vacuumMain = false
			s.vacuumArchive = false
			s.vacuumMu.Unlock()
			if closed {
				return
			}
			if doMain {
				s.mu.Lock()
				if !s.isClosed() && s.mainDB != nil {
					_, _ = s.mainDB.Exec(`PRAGMA incremental_vacuum(128)`)
				}
				s.mu.Unlock()
			}
			if doArch {
				s.mu.Lock()
				if !s.isClosed() && s.archiveDB != nil {
					_, _ = s.archiveDB.Exec(`PRAGMA incremental_vacuum(128)`)
				}
				s.mu.Unlock()
			}
		}
	}()
}

func (s *Store) isClosed() bool {
	s.vacuumMu.Lock()
	closed := s.vacuumClosed
	s.vacuumMu.Unlock()
	return closed
}

// scheduleIncrementalVacuum queues a debounced background incremental_vacuum so hot
// write endpoints (ArchiveSession, DeleteActiveSession) never block on disk page relocation.
func (s *Store) scheduleIncrementalVacuum(mainDB, archiveDB bool) {
	s.vacuumMu.Lock()
	if s.vacuumClosed {
		s.vacuumMu.Unlock()
		return
	}
	if mainDB {
		s.vacuumMain = true
	}
	if archiveDB {
		s.vacuumArchive = true
	}
	s.vacuumMu.Unlock()
	select {
	case s.vacuumCh <- struct{}{}:
	default:
	}
}

// Close closes both hot and cold SQLite handles cleanly after stopping background maintenance.
func (s *Store) Close() error {
	s.vacuumMu.Lock()
	alreadyClosed := s.vacuumClosed
	s.vacuumClosed = true
	s.vacuumMu.Unlock()
	if !alreadyClosed && s.vacuumStop != nil {
		close(s.vacuumStop)
		s.vacuumWG.Wait()
	}
	s.closeMainReadDB()
	e1 := s.mainDB.Close()
	e2 := s.archiveDB.Close()
	if e1 != nil {
		return e1
	}
	return e2
}

// DataDir returns the underlying directory path.
func (s *Store) DataDir() string { return s.dataDir }

// --- Preferences & Config Revision ---

// MultimodalProviderProfile stores a named provider profile (endpoint, key, driver, models)
// for non-chat modalities (Image Generation or Classifier/Jev).
type MultimodalProviderProfile struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Driver  string   `json:"driver"`            // image: openai_images|openrouter_images|xai_images|minimax_images; classifier: typesafe_system_one|openrouter_system_one
	BaseURL string   `json:"base_url"`          // Optional custom API endpoint
	APIKey  string   `json:"api_key,omitempty"` // Bearer API key (optional for local llama.cpp)
	Models  []string `json:"models,omitempty"`  // Configured model IDs under this provider
}

// ICEServerRecord persists user-configured STUN/TURN servers for WebRTC Display Streaming.
type ICEServerRecord struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// RecentModelEntry records a recently used or pinned (provider, model) pair for quick switching.
type RecentModelEntry struct {
	ProviderID string `json:"provider_id"`
	ModelID    string `json:"model_id"`
	LastUsedAt int64  `json:"last_used_at"`
	Pinned     bool   `json:"pinned,omitempty"`
}

type UserPreferences struct {
	Theme                        string                      `json:"theme"` // "dark" | "light" | "system"
	InterfaceTheme               string                      `json:"interface_theme,omitempty"`
	CustomThemes                 CustomThemes                `json:"custom_themes,omitempty"`
	AccentColor                  string                      `json:"accent_color,omitempty"`                  // "cobalt" | "indigo" | "emerald" | "amber" | "rose" | "graphite"
	CodeTheme                    string                      `json:"code_theme"`                              // e.g. "github-dark"
	TerminalTheme                string                      `json:"terminal_theme,omitempty"`                // e.g. "nex-dark" | "tokyo-night" | "dracula"
	TerminalFontSize             int                         `json:"terminal_font_size,omitempty"`            // Integrated terminal font size in px (10-24, default 13)
	TerminalCursorStyle          string                      `json:"terminal_cursor_style,omitempty"`         // "block" | "bar" | "underline"
	TerminalCursorBlink          bool                        `json:"terminal_cursor_blink"`                   // Blink the integrated terminal cursor
	TerminalScrollback           int                         `json:"terminal_scrollback,omitempty"`           // Scrollback buffer lines (1000-100000, default 10000)
	TerminalSmoothScroll         bool                        `json:"terminal_smooth_scroll"`                  // Smooth scrolling in the integrated terminal
	TerminalShell                string                      `json:"terminal_shell,omitempty"`                // "auto" | "bash" | "zsh" — shell for new terminal tabs
	FontFamily                   string                      `json:"font_family"`                             // UI body font
	MonoFontFamily               string                      `json:"mono_font_family"`                        // Code & terminal font
	ExpandThinking               bool                        `json:"expand_thinking"`                         // Auto-expand thinking blocks
	ShowLiveProcess              bool                        `json:"show_live_process"`                       // Expand all intermediate thinking & tool steps while a turn is running
	RunnerBadgeStyle             string                      `json:"runner_badge_style,omitempty"`            // "tinted" | "neutral"
	RunnerOrder                  []string                    `json:"runner_order,omitempty"`                  // custom sidebar runner order (runner IDs)
	PinnedRunnerIDs              []string                    `json:"pinned_runner_ids,omitempty"`             // pinned sidebar filter runner IDs (when > 3 runners)
	PinnedProjects               []string                    `json:"pinned_projects,omitempty"`               // pinned sidebar project keys (runner_id::workspace_path)
	ProviderOrder                []string                    `json:"provider_order,omitempty"`                // custom chat provider display order (provider IDs)
	ModelOrder                   map[string][]string         `json:"model_order,omitempty"`                   // custom per-provider model display order (provider ID -> model IDs)
	ModelEfforts                 map[string]string           `json:"model_efforts,omitempty"`                 // remembered per-model thinking effort ("providerID::modelID" -> effort|"off")
	DraftModelsByScope           map[string]string           `json:"draft_models_by_scope,omitempty"`         // remembered new-session default model ("ws::<runnerID>::<workspace>" or "runner::<runnerID>" -> "providerID::modelID")
	RecentModels                 []RecentModelEntry          `json:"recent_models,omitempty"`                 // recently used & pinned (provider, model) pairs for quick switching
	AutoArchiveAfterDays         int                         `json:"auto_archive_after_days"`                 // 0 = disabled
	CronAutoArchiveAfterDays     int                         `json:"cron_auto_archive_after_days"`            // Shorter retention for sess_cron_* runs (default 7 days; 0 = disabled)
	MemoryAutoExtract            bool                        `json:"memory_auto_extract"`                     // Background auto-extract after turns
	MemoryAutoDream              bool                        `json:"memory_auto_dream"`                       // Silent background sharded Dream consolidation
	MemoryArchiveRetentionDays   int                         `json:"memory_archive_retention_days"`           // Days to retain archived memories before tombstone GC (0 = forever)
	MemoryProviderID             string                      `json:"memory_provider_id"`                      // Optional dedicated provider for extract/dream
	MemoryModelID                string                      `json:"memory_model_id"`                         // Optional dedicated fast model for extract/dream
	TitleAutoRename              bool                        `json:"title_auto_rename"`                       // Auto-generate concise session titles after first turn
	TitleProviderID              string                      `json:"title_provider_id,omitempty"`             // Optional dedicated provider for AI session title generation
	TitleModelID                 string                      `json:"title_model_id,omitempty"`                // Optional dedicated lightweight model for AI session title generation
	BrowserEnabled               bool                        `json:"browser_enabled"`                         // Enable Browser Use capability
	BrowserMode                  string                      `json:"browser_mode"`                            // "managed_cdp" | "attach_cdp"
	BrowserHeadless              bool                        `json:"browser_headless"`                        // Launch Chromium headless (default true)
	BrowserProfileMode           string                      `json:"browser_profile_mode"`                    // "persistent" | "ephemeral"
	BrowserAttachURL             string                      `json:"browser_attach_url"`                      // Optional CDP HTTP/WS endpoint for attach_cdp
	BrowserExecutablePath        string                      `json:"browser_executable_path"`                 // Optional override Chrome/Chromium path
	BrowserDownloadMirror        string                      `json:"browser_download_mirror"`                 // Optional Chrome for Testing mirror URL
	BrowserAllowedDomains        []string                    `json:"browser_allowed_domains,omitempty"`       // Optional domain allowlist for browser navigation
	BrowserBlockedDomains        []string                    `json:"browser_blocked_domains,omitempty"`       // Optional domain blocklist for browser navigation
	ComputerEnabled              bool                        `json:"computer_enabled"`                        // Enable Remote Computer Use capability
	ComputerMode                 string                      `json:"computer_mode"`                           // "companion" | "host" | "sandbox"
	ComputerMaxLongEdge          int                         `json:"computer_max_long_edge"`                  // Downscale long edge of fallback screenshots (px)
	ComputerAutoScreenshot       bool                        `json:"computer_auto_screenshot"`                // Auto-observe screen after mutating actions
	ComputerStreamFPS            int                         `json:"computer_stream_fps"`                     // Fallback MJPEG stream frame rate
	ComputerStreamQuality        int                         `json:"computer_stream_quality"`                 // Fallback MJPEG stream JPEG quality (1-100)
	DisplayBrowserWebRTC         bool                        `json:"display_browser_webrtc"`                  // Enable WebRTC streaming for Browser Use when nex-display is available
	DisplayCodec                 string                      `json:"display_codec"`                           // "auto" | "h264" | "h265" | "av1"
	DisplayMaxFPS                int                         `json:"display_max_fps"`                         // 30 | 60
	DisplayMaxBitrateKbps        int                         `json:"display_max_bitrate_kbps"`                // Target max video bitrate in kbps
	DisplayICEServers            []ICEServerRecord           `json:"display_ice_servers"`                     // Custom STUN/TURN servers (explicit empty array => host candidates only, no external STUN)
	DisplayDownloadMirror        string                      `json:"display_download_mirror,omitempty"`       // Optional nex-display download mirror URL
	NotifyEnabled                bool                        `json:"notify_enabled"`                          // Master toggle for Web / Desktop / Mobile notifications
	NotifyOnComplete             bool                        `json:"notify_on_complete"`                      // Notify when a session run finishes
	NotifyOnInput                bool                        `json:"notify_on_input"`                         // Notify when question, approval, plan review, or handoff waits on user
	NotifyOnlyBackground         bool                        `json:"notify_only_background"`                  // Suppress notification when focused on the same active session
	ImageMode                    string                      `json:"image_mode"`                              // "" | "provider" | "standalone"
	ImageDriver                  string                      `json:"image_driver"`                            // "openai_images" | "openrouter_images" | "xai_images" | "minimax_images"
	ImageBaseURL                 string                      `json:"image_base_url"`                          // Standalone image API endpoint
	ImageAPIKey                  string                      `json:"image_api_key"`                           // Standalone image API key
	ImageProviderID              string                      `json:"image_provider_id"`                       // Optional dedicated provider for image generation (e.g. "openrouter", "openai", "xai", "minimax")
	ImageModelID                 string                      `json:"image_model_id"`                          // Optional default image model ID (e.g. "google/gemini-2.5-flash-image", "gpt-image-1", "grok-2-image", "image-01")
	ClassifierMode               string                      `json:"classifier_mode"`                         // "" | "provider" | "standalone"
	ClassifierDriver             string                      `json:"classifier_driver"`                       // "typesafe_system_one" | "openrouter_system_one"
	ClassifierProviderID         string                      `json:"classifier_provider_id"`                  // Optional dedicated provider for Jev/System One classifier
	ClassifierModelID            string                      `json:"classifier_model_id"`                     // Optional default classifier model ID (e.g. "jev-latest", "typesafe/jev-1.14")
	ClassifierBaseURL            string                      `json:"classifier_base_url"`                     // Standalone/custom System One endpoint (e.g. https://api.typesafe.ai/v1 or http://127.0.0.1:9931/v1)
	ClassifierAPIKey             string                      `json:"classifier_api_key"`                      // Standalone classifier API key
	JevAutoApproveEnabled        bool                        `json:"jev_auto_approve_enabled"`                // Use Jev guardrail to auto-approve safe gray-area tool calls
	JevAutoRouterEnabled         bool                        `json:"jev_auto_router_enabled"`                 // Use Jev classifier to auto-select model tier / thinking effort
	ImageProviders               []MultimodalProviderProfile `json:"image_providers,omitempty"`               // Multi-provider profiles for image generation
	ActiveImageProviderID        string                      `json:"active_image_provider_id,omitempty"`      // Default image provider ID (or "acp:<agent>")
	ActiveImageModelID           string                      `json:"active_image_model_id,omitempty"`         // Default image model ID (or "acp:<agent>")
	ImageACPAgents               map[string]bool             `json:"image_acp_agents,omitempty"`              // Per-ACP-agent image pool overrides (missing => built-in default)
	ClassifierProviders          []MultimodalProviderProfile `json:"classifier_providers,omitempty"`          // Multi-provider profiles for Jev/System One classifiers
	ActiveClassifierProviderID   string                      `json:"active_classifier_provider_id,omitempty"` // Single active classifier provider ID
	ActiveClassifierModelID      string                      `json:"active_classifier_model_id,omitempty"`    // Single active classifier model ID
	GlobalInstructions           string                      `json:"global_instructions,omitempty"`           // Global AGENTS.md content appended to all sessions
	ChatMaxTurns                 int                         `json:"chat_max_turns"`                          // 0 = unlimited
	SubagentMaxTurns             int                         `json:"subagent_max_turns"`                      // 0 = unlimited, default 40
	CronMaxTurns                 int                         `json:"cron_max_turns"`                          // 0 = unlimited, default 40
	GoalMaxRounds                int                         `json:"goal_max_rounds"`
	GoalMaxTurnsPerRound         int                         `json:"goal_max_turns_per_round"`
	GoalMaxConsecutiveNoProgress int                         `json:"goal_max_consecutive_no_progress"`
	GoalVerifierProviderID       string                      `json:"goal_verifier_provider_id"`
	GoalVerifierModelID          string                      `json:"goal_verifier_model_id"`
	AutoCheckUpdates             bool                        `json:"auto_check_updates"`
	AutoDownloadUpdates          bool                        `json:"auto_download_updates"`
	SkippedUpdateVersion         string                      `json:"skipped_update_version,omitempty"`
	STTEnabled                   bool                        `json:"stt_enabled"`
	STTEngine                    string                      `json:"stt_engine,omitempty"`     // "auto" | "api" | "browser"
	STTBaseURL                   string                      `json:"stt_base_url,omitempty"`   // OpenAI-compatible base URL (e.g. https://api.openai.com/v1, https://api.groq.com/openai/v1)
	STTAPIKey                    string                      `json:"stt_api_key,omitempty"`    // API key (server-side only)
	STTModel                     string                      `json:"stt_model,omitempty"`      // e.g. gpt-4o-mini-transcribe, whisper-1, whisper-large-v3-turbo
	STTLanguage                  string                      `json:"stt_language,omitempty"`   // "" (auto) | "zh" | "en" | etc.
	STTAutoSend                  bool                        `json:"stt_auto_send"`            // Auto-send transcribed text immediately
	WebSearchBackend             string                      `json:"web_search_backend"`       // "auto" (env SearXNG or DuckDuckGo) | "duckduckgo" | "searxng" | "deepseek"
	WebSearchSearxURL            string                      `json:"web_search_searx_url"`     // SearXNG endpoint used by the "searxng" backend
	WebSearchProviderID          string                      `json:"web_search_provider_id"`   // Provider used by the "deepseek" backend (must point at api.deepseek.com)
	ModelsDevURL                 string                      `json:"models_dev_url,omitempty"` // Custom models.dev JSON URL (empty => https://models.dev/api.json)
	WorktreeEnabled              bool                        `json:"worktree_enabled"`
	WorktreeBaseDir              string                      `json:"worktree_base_dir,omitempty"`
	WorktreeDefaultBaseRefMode   string                      `json:"worktree_default_base_ref_mode,omitempty"` // "remote_head" | "local_head"
	WorktreeDefaultBranchMode    string                      `json:"worktree_default_branch_mode,omitempty"`   // "branch" | "detached"
	WorktreeBranchPrefix         string                      `json:"worktree_branch_prefix,omitempty"`         // default "nex/"
	WorktreeCopyIgnoredFiles     bool                        `json:"worktree_copy_ignored_files"`
	WorktreeGlobalIncludes       []string                    `json:"worktree_global_includes,omitempty"`
	WorktreeRunSetupHooks        bool                        `json:"worktree_run_setup_hooks"`
	WorktreeSetupTimeoutSec      int                         `json:"worktree_setup_timeout_sec,omitempty"`
	WorktreeAutoCleanupOnExit    bool                        `json:"worktree_auto_cleanup_on_exit"`
	WorktreeAutoGCEnabled        bool                        `json:"worktree_auto_gc_enabled"`
	WorktreeGCMaxCountPerRunner  int                         `json:"worktree_gc_max_count_per_runner,omitempty"`
	WorktreeGCIdleHours          int                         `json:"worktree_gc_idle_hours,omitempty"`
	WorktreeGCIntervalHours      int                         `json:"worktree_gc_interval_hours,omitempty"`
}

func DefaultUserPreferences() UserPreferences {
	return UserPreferences{
		Theme:                        "dark",
		CodeTheme:                    "github-dark",
		TerminalTheme:                "nex-dark",
		TerminalFontSize:             13,
		TerminalCursorStyle:          "block",
		TerminalCursorBlink:          true,
		TerminalScrollback:           10000,
		TerminalSmoothScroll:         true,
		TerminalShell:                "auto",
		FontFamily:                   "Inter, system-ui, sans-serif",
		MonoFontFamily:               "JetBrains Mono, Menlo, monospace",
		ExpandThinking:               false,
		ShowLiveProcess:              false,
		AutoArchiveAfterDays:         30,
		CronAutoArchiveAfterDays:     7,
		MemoryAutoExtract:            true,
		MemoryAutoDream:              true,
		MemoryArchiveRetentionDays:   60,
		MemoryProviderID:             "",
		MemoryModelID:                "",
		TitleAutoRename:              true,
		TitleProviderID:              "",
		TitleModelID:                 "",
		BrowserEnabled:               true,
		BrowserMode:                  "managed_cdp",
		BrowserHeadless:              true,
		BrowserProfileMode:           "persistent",
		BrowserAttachURL:             "",
		BrowserExecutablePath:        "",
		BrowserDownloadMirror:        "",
		ComputerEnabled:              true,
		ComputerMode:                 "companion",
		ComputerMaxLongEdge:          1280,
		ComputerAutoScreenshot:       true,
		ComputerStreamFPS:            4,
		ComputerStreamQuality:        65,
		DisplayBrowserWebRTC:         true,
		DisplayCodec:                 "auto",
		DisplayMaxFPS:                30,
		DisplayMaxBitrateKbps:        6000,
		DisplayICEServers:            []ICEServerRecord{{URLs: []string{"stun:stun.l.google.com:19302"}}},
		DisplayDownloadMirror:        "",
		NotifyEnabled:                true,
		NotifyOnComplete:             true,
		NotifyOnInput:                true,
		NotifyOnlyBackground:         true,
		ChatMaxTurns:                 0,
		SubagentMaxTurns:             40,
		CronMaxTurns:                 40,
		GoalMaxRounds:                8,
		GoalMaxTurnsPerRound:         40,
		GoalMaxConsecutiveNoProgress: 2,
		GoalVerifierProviderID:       "",
		GoalVerifierModelID:          "",
		AutoCheckUpdates:             true,
		AutoDownloadUpdates:          false,
		STTEnabled:                   true,
		STTEngine:                    "auto",
		STTModel:                     "gpt-4o-mini-transcribe",
		STTLanguage:                  "",
		STTAutoSend:                  false,
		WebSearchBackend:             "auto",
		WebSearchSearxURL:            "",
		WebSearchProviderID:          "",
		WorktreeEnabled:              true,
		WorktreeBaseDir:              "",
		WorktreeDefaultBaseRefMode:   "remote_head",
		WorktreeDefaultBranchMode:    "branch",
		WorktreeBranchPrefix:         "nex/",
		WorktreeCopyIgnoredFiles:     true,
		WorktreeRunSetupHooks:        true,
		WorktreeSetupTimeoutSec:      180,
		WorktreeAutoCleanupOnExit:    true,
		WorktreeAutoGCEnabled:        true,
		WorktreeGCMaxCountPerRunner:  25,
		WorktreeGCIdleHours:          168,
		WorktreeGCIntervalHours:      6,
	}
}

func (s *Store) GetUserPreferences(ctx context.Context) (UserPreferences, error) {
	var raw string
	err := s.mainDB.QueryRowContext(ctx, `SELECT value_json FROM kv_settings WHERE key = 'user_preferences'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultUserPreferences(), nil
	}
	if err != nil {
		return UserPreferences{}, err
	}
	prefs := DefaultUserPreferences()
	if err := json.Unmarshal([]byte(raw), &prefs); err != nil {
		return prefs, err
	}
	return prefs, nil
}

func (s *Store) SaveUserPreferences(ctx context.Context, prefs UserPreferences) error {
	b, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	_, err = s.mainDB.ExecContext(ctx, `
		INSERT INTO kv_settings (key, value_json, updated_at) VALUES ('user_preferences', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at
	`, string(b), time.Now().UnixMilli())
	return err
}

func (s *Store) BumpConfigRev(ctx context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rev, _ := s.GetConfigRev(ctx)
	rev++
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO kv_settings (key, value_json, updated_at) VALUES ('config_rev', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at
	`, fmt.Sprintf("%d", rev), time.Now().UnixMilli())
	return rev, err
}

func (s *Store) GetConfigRev(ctx context.Context) (int64, error) {
	var raw string
	err := s.mainDB.QueryRowContext(ctx, `SELECT value_json FROM kv_settings WHERE key = 'config_rev'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var rev int64
	_, _ = fmt.Sscanf(raw, "%d", &rev)
	return rev, nil
}

// GetKVSetting returns a raw JSON/string setting stored in kv_settings.
func (s *Store) GetKVSetting(ctx context.Context, key string) (string, error) {
	var raw string
	err := s.mainDB.QueryRowContext(ctx, `SELECT value_json FROM kv_settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return raw, err
}

// SetKVSetting upserts a raw JSON/string setting in kv_settings.
func (s *Store) SetKVSetting(ctx context.Context, key, value string) error {
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO kv_settings (key, value_json, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at
	`, key, value, time.Now().UnixMilli())
	return err
}

// --- Providers & Models ---

type ProviderRecord struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Driver           ai.Driver         `json:"driver"`
	BaseURL          string            `json:"base_url"`
	APIKey           string            `json:"api_key"`
	ProxyMode        string            `json:"proxy_mode"`                   // "direct" | "server_proxy"
	AllowedRunnerIDs []string          `json:"allowed_runner_ids,omitempty"` // empty => visible to all runners
	ExtraHeaders     map[string]string `json:"extra_headers,omitempty"`
	ProxyURL         string            `json:"proxy_url,omitempty"`
	PluginID         string            `json:"plugin_id,omitempty"`
	Enabled          bool              `json:"enabled"`
	UpdatedAt        int64             `json:"updated_at"`
}

func (s *Store) UpsertProvider(ctx context.Context, p ProviderRecord) error {
	if p.ProxyMode == "" {
		p.ProxyMode = "direct"
	}
	if p.UpdatedAt == 0 {
		p.UpdatedAt = time.Now().UnixMilli()
	}
	en := 0
	if p.Enabled {
		en = 1
	}
	allowedJSON := "[]"
	if len(p.AllowedRunnerIDs) > 0 {
		clean := make([]string, 0, len(p.AllowedRunnerIDs))
		seen := make(map[string]bool, len(p.AllowedRunnerIDs))
		for _, rid := range p.AllowedRunnerIDs {
			rid = strings.TrimSpace(rid)
			if rid != "" && !seen[rid] {
				seen[rid] = true
				clean = append(clean, rid)
			}
		}
		if b, err := json.Marshal(clean); err == nil {
			allowedJSON = string(b)
		}
	}
	headersJSON := "{}"
	if len(p.ExtraHeaders) > 0 {
		if b, err := json.Marshal(p.ExtraHeaders); err == nil {
			headersJSON = string(b)
		}
	}
	_, err := s.mainDB.ExecContext(ctx, `
		INSERT INTO providers (id, name, driver, base_url, api_key, proxy_mode, allowed_runners_json, extra_headers_json, proxy_url, plugin_id, enabled, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, driver=excluded.driver, base_url=excluded.base_url,
			api_key=excluded.api_key, proxy_mode=excluded.proxy_mode, allowed_runners_json=excluded.allowed_runners_json,
			extra_headers_json=excluded.extra_headers_json, proxy_url=excluded.proxy_url, plugin_id=excluded.plugin_id,
			enabled=excluded.enabled, updated_at=excluded.updated_at
	`, p.ID, p.Name, string(p.Driver), p.BaseURL, p.APIKey, p.ProxyMode, allowedJSON, headersJSON, p.ProxyURL, p.PluginID, en, p.UpdatedAt)
	if err == nil {
		_, _ = s.BumpConfigRev(ctx)
	}
	return err
}

func (s *Store) GetProvider(ctx context.Context, id string) (*ProviderRecord, error) {
	var p ProviderRecord
	var drv, allowedJSON, headersJSON string
	var en int
	err := s.mainDB.QueryRowContext(ctx, `SELECT id, name, driver, base_url, api_key, proxy_mode, COALESCE(allowed_runners_json, '[]'), COALESCE(extra_headers_json, '{}'), COALESCE(proxy_url, ''), COALESCE(plugin_id, ''), enabled, updated_at FROM providers WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &drv, &p.BaseURL, &p.APIKey, &p.ProxyMode, &allowedJSON, &headersJSON, &p.ProxyURL, &p.PluginID, &en, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	p.Driver = ai.Driver(drv)
	p.Enabled = en == 1
	_ = json.Unmarshal([]byte(allowedJSON), &p.AllowedRunnerIDs)
	if strings.TrimSpace(headersJSON) != "" && headersJSON != "{}" {
		_ = json.Unmarshal([]byte(headersJSON), &p.ExtraHeaders)
	}
	return &p, nil
}

func (s *Store) ListProviders(ctx context.Context) ([]ProviderRecord, error) {
	rows, err := s.mainDB.QueryContext(ctx, `SELECT id, name, driver, base_url, api_key, proxy_mode, COALESCE(allowed_runners_json, '[]'), COALESCE(extra_headers_json, '{}'), COALESCE(proxy_url, ''), COALESCE(plugin_id, ''), enabled, updated_at FROM providers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProviderRecord
	for rows.Next() {
		var p ProviderRecord
		var drv, allowedJSON, headersJSON string
		var en int
		if err := rows.Scan(&p.ID, &p.Name, &drv, &p.BaseURL, &p.APIKey, &p.ProxyMode, &allowedJSON, &headersJSON, &p.ProxyURL, &p.PluginID, &en, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Driver = ai.Driver(drv)
		p.Enabled = en == 1
		_ = json.Unmarshal([]byte(allowedJSON), &p.AllowedRunnerIDs)
		if strings.TrimSpace(headersJSON) != "" && headersJSON != "{}" {
			_ = json.Unmarshal([]byte(headersJSON), &p.ExtraHeaders)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeleteProvider(ctx context.Context, id string) error {
	_, err := s.mainDB.ExecContext(ctx, `DELETE FROM providers WHERE id = ?`, id)
	if err == nil {
		_, _ = s.BumpConfigRev(ctx)
	}
	return err
}

// UpsertModelsBatch inserts or updates models. If overwriteCustom is false, rows with source='custom' are preserved.
func (s *Store) UpsertModelsBatch(ctx context.Context, models []ai.ModelMeta, overwriteCustom bool) error {
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, m := range models {
		src := m.Source
		if src == "" {
			src = "models.dev"
		}
		if !overwriteCustom && src != "custom" {
			var existingSrc string
			err := tx.QueryRowContext(ctx, `SELECT source FROM models WHERE provider_id = ? AND id = ?`, m.ProviderID, m.ID).Scan(&existingSrc)
			if err == nil && existingSrc == "custom" {
				continue
			}
		}
		levelsJSON := ""
		if len(m.ReasoningLevels) > 0 {
			if b, jErr := json.Marshal(m.ReasoningLevels); jErr == nil {
				levelsJSON = string(b)
			}
		}
		mapJSON := ""
		if len(m.ReasoningMap) > 0 {
			if b, jErr := json.Marshal(m.ReasoningMap); jErr == nil {
				mapJSON = string(b)
			}
		}
		tiersJSON := ""
		if len(m.Pricing.Tiers) > 0 {
			if b, jErr := json.Marshal(m.Pricing.Tiers); jErr == nil {
				tiersJSON = string(b)
			}
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO models (
				id, provider_id, display_name, source, context_window, max_output_tokens, auto_compact_threshold_pct,
				supports_vision, supports_pdf, supports_audio, supports_video, supports_tools, supports_reasoning, supports_caching,
				cost_input_per_1m, cost_output_per_1m, cost_cache_read_per_1m, cost_cache_write_per_1m, pricing_tiers_json,
				reasoning_levels_json, reasoning_map_json, enabled
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
			ON CONFLICT(provider_id, id) DO UPDATE SET
				display_name=excluded.display_name, source=excluded.source,
				context_window=excluded.context_window, max_output_tokens=excluded.max_output_tokens,
				auto_compact_threshold_pct=excluded.auto_compact_threshold_pct,
				supports_vision=excluded.supports_vision, supports_pdf=excluded.supports_pdf,
				supports_audio=excluded.supports_audio, supports_video=excluded.supports_video,
				supports_tools=excluded.supports_tools, supports_reasoning=excluded.supports_reasoning,
				supports_caching=excluded.supports_caching,
				cost_input_per_1m=excluded.cost_input_per_1m, cost_output_per_1m=excluded.cost_output_per_1m,
				cost_cache_read_per_1m=excluded.cost_cache_read_per_1m, cost_cache_write_per_1m=excluded.cost_cache_write_per_1m,
				pricing_tiers_json=excluded.pricing_tiers_json,
				reasoning_levels_json=excluded.reasoning_levels_json, reasoning_map_json=excluded.reasoning_map_json
		`, m.ID, m.ProviderID, m.DisplayName, src, m.ContextWindow, m.MaxOutputTokens, m.AutoCompactThresholdPct,
			b2i(m.SupportsVision), b2i(m.SupportsPDF), b2i(m.SupportsAudio), b2i(m.SupportsVideo),
			b2i(m.SupportsTools), b2i(m.SupportsReasoning), b2i(m.SupportsCaching),
			m.Pricing.InputPer1M, m.Pricing.OutputPer1M, m.Pricing.CacheReadPer1M, m.Pricing.CacheWritePer1M, tiersJSON,
			levelsJSON, mapJSON,
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GetModel(ctx context.Context, providerID, modelID string) (*ai.ModelMeta, error) {
	var m ai.ModelMeta
	var vis, pdf, aud, vid, tls, rsn, cch, en int
	var tiersJSON, levelsJSON, mapJSON string
	err := s.mainDB.QueryRowContext(ctx, `
		SELECT id, provider_id, display_name, source, context_window, max_output_tokens, auto_compact_threshold_pct,
		       supports_vision, supports_pdf, supports_audio, supports_video, supports_tools, supports_reasoning, supports_caching,
		       cost_input_per_1m, cost_output_per_1m, cost_cache_read_per_1m, cost_cache_write_per_1m, pricing_tiers_json,
		       reasoning_levels_json, reasoning_map_json, enabled
		FROM models WHERE provider_id = ? AND id = ?
	`, providerID, modelID).Scan(
		&m.ID, &m.ProviderID, &m.DisplayName, &m.Source, &m.ContextWindow, &m.MaxOutputTokens, &m.AutoCompactThresholdPct,
		&vis, &pdf, &aud, &vid, &tls, &rsn, &cch,
		&m.Pricing.InputPer1M, &m.Pricing.OutputPer1M, &m.Pricing.CacheReadPer1M, &m.Pricing.CacheWritePer1M, &tiersJSON,
		&levelsJSON, &mapJSON, &en,
	)
	if err != nil {
		return nil, err
	}
	m.SupportsVision = vis == 1
	m.SupportsPDF = pdf == 1
	m.SupportsAudio = aud == 1
	m.SupportsVideo = vid == 1
	m.SupportsTools = tls == 1
	m.SupportsReasoning = rsn == 1
	m.SupportsCaching = cch == 1
	if tiersJSON != "" {
		_ = json.Unmarshal([]byte(tiersJSON), &m.Pricing.Tiers)
	}
	if levelsJSON != "" {
		_ = json.Unmarshal([]byte(levelsJSON), &m.ReasoningLevels)
	}
	if mapJSON != "" {
		_ = json.Unmarshal([]byte(mapJSON), &m.ReasoningMap)
	}
	m.ReasoningLevels = ai.DefaultReasoningLevels(m)
	return &m, nil
}

func (s *Store) ListModels(ctx context.Context, providerID string) ([]ai.ModelMeta, error) {
	q := `SELECT id, provider_id, display_name, source, context_window, max_output_tokens, auto_compact_threshold_pct,
	             supports_vision, supports_pdf, supports_audio, supports_video, supports_tools, supports_reasoning, supports_caching,
	             cost_input_per_1m, cost_output_per_1m, cost_cache_read_per_1m, cost_cache_write_per_1m, pricing_tiers_json,
	             reasoning_levels_json, reasoning_map_json
	      FROM models`
	var args []any
	if providerID != "" {
		q += ` WHERE provider_id = ?`
		args = append(args, providerID)
	}
	q += ` ORDER BY provider_id, id`
	rows, err := s.mainDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ai.ModelMeta
	for rows.Next() {
		var m ai.ModelMeta
		var vis, pdf, aud, vid, tls, rsn, cch int
		var tiersJSON, levelsJSON, mapJSON string
		if err := rows.Scan(&m.ID, &m.ProviderID, &m.DisplayName, &m.Source, &m.ContextWindow, &m.MaxOutputTokens, &m.AutoCompactThresholdPct,
			&vis, &pdf, &aud, &vid, &tls, &rsn, &cch,
			&m.Pricing.InputPer1M, &m.Pricing.OutputPer1M, &m.Pricing.CacheReadPer1M, &m.Pricing.CacheWritePer1M, &tiersJSON,
			&levelsJSON, &mapJSON); err != nil {
			return nil, err
		}
		m.SupportsVision = vis == 1
		m.SupportsPDF = pdf == 1
		m.SupportsAudio = aud == 1
		m.SupportsVideo = vid == 1
		m.SupportsTools = tls == 1
		m.SupportsReasoning = rsn == 1
		m.SupportsCaching = cch == 1
		if tiersJSON != "" {
			_ = json.Unmarshal([]byte(tiersJSON), &m.Pricing.Tiers)
		}
		if levelsJSON != "" {
			_ = json.Unmarshal([]byte(levelsJSON), &m.ReasoningLevels)
		}
		if mapJSON != "" {
			_ = json.Unmarshal([]byte(mapJSON), &m.ReasoningMap)
		}
		m.ReasoningLevels = ai.DefaultReasoningLevels(m)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) DeleteModel(ctx context.Context, providerID, id string) error {
	var err error
	if providerID != "" {
		_, err = s.mainDB.ExecContext(ctx, `DELETE FROM models WHERE provider_id = ? AND id = ?`, providerID, id)
	} else {
		_, err = s.mainDB.ExecContext(ctx, `DELETE FROM models WHERE id = ?`, id)
	}
	if err == nil {
		_, _ = s.BumpConfigRev(ctx)
	}
	return err
}

// DeleteModelsByProvider deletes all registered models belonging to a single provider.
func (s *Store) DeleteModelsByProvider(ctx context.Context, providerID string) (int64, error) {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return 0, errors.New("provider_id is required")
	}
	res, err := s.mainDB.ExecContext(ctx, `DELETE FROM models WHERE provider_id = ?`, providerID)
	if err != nil {
		return 0, err
	}
	_, _ = s.BumpConfigRev(ctx)
	n, _ := res.RowsAffected()
	return n, nil
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}

func newID(prefix string) string {
	return prefix + "_" + uuid.NewString()
}
