package runner

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
)

const (
	envProbeCmdTimeout = 500 * time.Millisecond
	maxKnownRepoScan   = 16
)

type toolchainProbeSpec struct {
	Name string
	Cmd  string
	Args []string
}

var defaultToolchainProbes = []toolchainProbeSpec{
	{Name: "go", Cmd: "go", Args: []string{"version"}},
	{Name: "node", Cmd: "node", Args: []string{"--version"}},
	{Name: "python3", Cmd: "python3", Args: []string{"--version"}},
	{Name: "cargo", Cmd: "cargo", Args: []string{"--version"}},
	{Name: "docker", Cmd: "docker", Args: []string{"--version"}},
	{Name: "xcodebuild", Cmd: "xcodebuild", Args: []string{"-version"}},
	{Name: "git", Cmd: "git", Args: []string{"--version"}},
	{Name: "gh", Cmd: "gh", Args: []string{"--version"}},
}

// ProbeRunnerEnvironment gathers lightweight OS, hardware, toolchain, MCP, and git repo hints
// for cross-runner discovery. All subprocess checks use strict 500ms timeouts and strip URL credentials.
func ProbeRunnerEnvironment(
	ctx context.Context,
	workspaceDefault string,
	localMCPs []string,
	browserReady bool,
) *protocol.RunnerEnvironmentProfile {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()

	prof := &protocol.RunnerEnvironmentProfile{
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		CPUCores:     runtime.NumCPU(),
		HasGUI:       detectHasGUI(),
		BrowserReady: browserReady,
		Toolchains:   make(map[string]string),
	}

	var mu sync.Mutex
	var wg sync.WaitGroup

	// 1. Probe RAM (best effort)
	wg.Add(1)
	go func() {
		defer wg.Done()
		memGB := probeMemoryGB(probeCtx)
		if memGB > 0 {
			mu.Lock()
			prof.MemoryGB = memGB
			mu.Unlock()
		}
	}()

	// 2. Probe GPU (best effort)
	wg.Add(1)
	go func() {
		defer wg.Done()
		gpu := probeGPU(probeCtx)
		if gpu != "" {
			mu.Lock()
			prof.GPU = gpu
			mu.Unlock()
		}
	}()

	// 3. Probe whitelisted toolchains concurrently
	for _, spec := range defaultToolchainProbes {
		spec := spec
		if spec.Name == "xcodebuild" && runtime.GOOS != "darwin" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ver := probeToolchainVersion(probeCtx, spec); ver != "" {
				mu.Lock()
				prof.Toolchains[spec.Name] = ver
				mu.Unlock()
			}
		}()
	}

	// 4. Probe known git repos under workspaceDefault
	if strings.TrimSpace(workspaceDefault) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			repos := probeKnownRepos(probeCtx, workspaceDefault)
			if len(repos) > 0 {
				mu.Lock()
				prof.KnownRepos = repos
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	if len(prof.Toolchains) == 0 {
		prof.Toolchains = nil
	}
	if len(localMCPs) > 0 {
		seen := make(map[string]bool, len(localMCPs))
		cleaned := make([]string, 0, len(localMCPs))
		for _, m := range localMCPs {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			cleaned = append(cleaned, trimmed)
		}
		sort.Strings(cleaned)
		prof.LocalMCPs = cleaned
	}
	return prof
}

func detectHasGUI() bool {
	switch runtime.GOOS {
	case "darwin", "windows":
		return true
	case "linux":
		return strings.TrimSpace(os.Getenv("DISPLAY")) != "" ||
			strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != ""
	default:
		return false
	}
}

func runProbeCommand(ctx context.Context, dir, bin string, args ...string) (string, error) {
	if _, err := exec.LookPath(bin); err != nil {
		return "", err
	}
	cCtx, cancel := context.WithTimeout(ctx, envProbeCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(cCtx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

func probeMemoryGB(ctx context.Context) int {
	switch runtime.GOOS {
	case "darwin":
		raw, err := runProbeCommand(ctx, "", "sysctl", "-n", "hw.memsize")
		if err != nil {
			return 0
		}
		bytesVal, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
		if err != nil || bytesVal == 0 {
			return 0
		}
		gb := int((bytesVal + (1<<30)/2) >> 30)
		if gb < 1 {
			gb = 1
		}
		return gb
	case "linux":
		data, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					kb, err := strconv.ParseUint(fields[1], 10, 64)
					if err == nil && kb > 0 {
						gb := int((kb + 512*1024) / (1024 * 1024))
						if gb < 1 {
							gb = 1
						}
						return gb
					}
				}
				break
			}
		}
	}
	return 0
}

func probeGPU(ctx context.Context) string {
	if out, err := runProbeCommand(ctx, "", "nvidia-smi", "--query-gpu=name", "--format=csv,noheader"); err == nil && out != "" {
		first := strings.TrimSpace(strings.Split(out, "\n")[0])
		if first != "" {
			return truncateProbeField(first, 64)
		}
	}
	if runtime.GOOS == "darwin" {
		if out, err := runProbeCommand(ctx, "", "sysctl", "-n", "machdep.cpu.brand_string"); err == nil && strings.Contains(out, "Apple") {
			return truncateProbeField(out+" GPU", 64)
		}
		if runtime.GOARCH == "arm64" {
			return "Apple Silicon GPU"
		}
	}
	return ""
}

func probeToolchainVersion(ctx context.Context, spec toolchainProbeSpec) string {
	out, err := runProbeCommand(ctx, "", spec.Cmd, spec.Args...)
	if err != nil || out == "" {
		return ""
	}
	firstLine := strings.TrimSpace(strings.Split(out, "\n")[0])
	if firstLine == "" {
		return ""
	}
	// Clean common prefixes for compact badge display
	switch spec.Name {
	case "go":
		fields := strings.Fields(firstLine)
		for _, f := range fields {
			if strings.HasPrefix(f, "go1.") || strings.HasPrefix(f, "go2.") {
				return truncateProbeField(strings.TrimPrefix(f, "go"), 48)
			}
		}
	case "git":
		firstLine = strings.TrimPrefix(firstLine, "git version ")
	case "python3":
		firstLine = strings.TrimPrefix(firstLine, "Python ")
	case "node":
		firstLine = strings.TrimPrefix(firstLine, "v")
	}
	return truncateProbeField(firstLine, 48)
}

func probeKnownRepos(ctx context.Context, root string) []protocol.KnownRepoHint {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	var candidates []string
	if isGitDir(root) {
		candidates = append(candidates, root)
	}
	entries, err := os.ReadDir(root)
	if err == nil {
		for _, ent := range entries {
			if len(candidates) >= maxKnownRepoScan {
				break
			}
			if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
				continue
			}
			child := filepath.Join(root, ent.Name())
			if isGitDir(child) {
				candidates = append(candidates, child)
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	var out []protocol.KnownRepoHint
	for _, dir := range candidates {
		if ctx.Err() != nil {
			break
		}
		remote, _ := runProbeCommand(ctx, dir, "git", "config", "--get", "remote.origin.url")
		remote = SanitizeGitRemoteURL(remote)
		branch, _ := runProbeCommand(ctx, dir, "git", "rev-parse", "--abbrev-ref", "HEAD")
		if remote == "" && branch == "" {
			continue
		}
		out = append(out, protocol.KnownRepoHint{
			Path:      dir,
			RemoteURL: remote,
			Branch:    branch,
		})
	}
	return out
}

func isGitDir(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && (info.IsDir() || info.Mode().IsRegular())
}

// SanitizeGitRemoteURL removes any embedded username, password, or token from HTTP(S) git remote URLs.
func SanitizeGitRemoteURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return trimmed
		}
		u.User = nil
		return u.String()
	}
	return trimmed
}

// NormalizeGitRemoteURL normalizes ssh/https git URLs into a comparable canonical host/path form
// so two runners with ssh vs https remotes for the same repo still match cleanly.
func NormalizeGitRemoteURL(raw string) string {
	s := SanitizeGitRemoteURL(raw)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.TrimSuffix(s, "/")
	s = strings.TrimSuffix(s, ".git")

	// scp-like syntax: git@github.com:org/repo -> github.com/org/repo
	if !strings.Contains(s, "://") {
		if at := strings.Index(s, "@"); at >= 0 {
			s = s[at+1:]
		}
		if colon := strings.Index(s, ":"); colon > 0 && !strings.Contains(s[:colon], "/") {
			s = s[:colon] + "/" + strings.TrimPrefix(s[colon+1:], "/")
		}
		return strings.ToLower(strings.TrimPrefix(s, "/"))
	}

	u, err := url.Parse(s)
	if err != nil {
		return strings.ToLower(s)
	}
	host := strings.ToLower(u.Hostname())
	p := strings.TrimPrefix(strings.TrimSuffix(u.Path, ".git"), "/")
	if host == "" {
		return strings.ToLower(p)
	}
	return host + "/" + strings.ToLower(p)
}

func truncateProbeField(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max])
}
