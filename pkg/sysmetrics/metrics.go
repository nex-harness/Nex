package sysmetrics

import (
	"context"
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

// ChildProcessMetric summarizes a single descendant process (e.g. MCP server, ACP agent, PTY, browser, WebView).
type ChildProcessMetric struct {
	PID      int     `json:"pid"`
	Name     string  `json:"name"`
	RSSBytes uint64  `json:"rss_bytes"`
	CPUPct   float64 `json:"cpu_pct"`
}

// Snapshot captures process, Go runtime, child process tree, and host machine resource usage.
type Snapshot struct {
	TimestampMs int64  `json:"timestamp_ms"`
	PID         int    `json:"pid"`
	Hostname    string `json:"hostname,omitempty"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	GoVersion   string `json:"go_version"`
	UptimeSec   int64  `json:"uptime_sec"`
	CPUCores    int    `json:"cpu_cores"`

	// Process-level metrics
	ProcessCPUPct   float64 `json:"process_cpu_pct"`
	ProcessRSSBytes uint64  `json:"process_rss_bytes"`
	OpenFDs         int     `json:"open_fds,omitempty"`

	// Descendant process tree metrics (MCP/ACP/PTY/Browser/WebView helpers)
	ChildProcessCount int                  `json:"child_process_count,omitempty"`
	ChildRSSBytes     uint64               `json:"child_rss_bytes,omitempty"`
	ChildCPUPct       float64              `json:"child_cpu_pct,omitempty"`
	TopChildren       []ChildProcessMetric `json:"top_children,omitempty"`

	// Go runtime metrics
	GoHeapAllocBytes  uint64 `json:"go_heap_alloc_bytes"`
	GoHeapInuseBytes  uint64 `json:"go_heap_inuse_bytes"`
	GoHeapSysBytes    uint64 `json:"go_heap_sys_bytes"`
	GoStackInuseBytes uint64 `json:"go_stack_inuse_bytes"`
	GoSysBytes        uint64 `json:"go_sys_bytes"`
	GoMemLimitBytes   int64  `json:"go_mem_limit_bytes,omitempty"`
	Goroutines        int    `json:"goroutines"`
	NumGC             uint32 `json:"num_gc"`
	LastGCPauseUs     uint64 `json:"last_gc_pause_us,omitempty"`

	// Host machine metrics
	HostCPUPct        *float64 `json:"host_cpu_pct,omitempty"`
	HostMemTotalBytes uint64   `json:"host_mem_total_bytes,omitempty"`
	HostMemUsedBytes  uint64   `json:"host_mem_used_bytes,omitempty"`
	HostMemAvailBytes uint64   `json:"host_mem_avail_bytes,omitempty"`
	HostLoad1         *float64 `json:"host_load_1,omitempty"`
	HostLoad5         *float64 `json:"host_load_5,omitempty"`
	HostLoad15        *float64 `json:"host_load_15,omitempty"`
}

const (
	maxTopChildren     = 6
	sampleCacheWindow  = 500 * time.Millisecond
	staleDeltaWindow   = 30 * time.Second
	osProbeTimeout     = 1200 * time.Millisecond
)

type osSample struct {
	processRSSBytes   uint64
	processCPUPctHint *float64
	openFDs           int
	childCount        int
	childRSSBytes     uint64
	childCPUPct       float64
	topChildren       []ChildProcessMetric
	hostCPUPct        *float64
	hostMemTotalBytes uint64
	hostMemUsedBytes  uint64
	hostMemAvailBytes uint64
	hostLoad1         *float64
	hostLoad5         *float64
	hostLoad15        *float64
}

// Sampler maintains stateful deltas (CPU time, host CPU ticks) for accurate resource snapshots.
type Sampler struct {
	mu        sync.Mutex
	startedAt time.Time
	hostname  string
	pid       int

	prevWall   time.Time
	prevProcNS int64
	hasPrevCPU bool

	lastSnapAt time.Time
	lastSnap   *Snapshot

	platform platformState
}

// NewSampler creates a process/host resource sampler anchored at the current time.
func NewSampler() *Sampler {
	host, _ := os.Hostname()
	s := &Sampler{
		startedAt: time.Now(),
		hostname:  host,
		pid:       os.Getpid(),
	}
	if ns, ok := readProcessCPUTimeNS(); ok {
		s.prevWall = time.Now()
		s.prevProcNS = ns
		s.hasPrevCPU = true
	}
	s.platform.init()
	return s
}

// Sample captures a fresh Snapshot (reusing a cached snapshot if sampled within 500ms).
func (s *Sampler) Sample(ctx context.Context) *Snapshot {
	return s.sample(ctx, false)
}

// TriggerGC runs Go garbage collection and returns unused pages to the OS, then returns a fresh Snapshot.
func (s *Sampler) TriggerGC(ctx context.Context) *Snapshot {
	runtime.GC()
	debug.FreeOSMemory()
	return s.sample(ctx, true)
}

func (s *Sampler) sample(ctx context.Context, bypassCache bool) *Snapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if !bypassCache && s.lastSnap != nil && now.Sub(s.lastSnapAt) < sampleCacheWindow {
		cp := *s.lastSnap
		if len(s.lastSnap.TopChildren) > 0 {
			cp.TopChildren = append([]ChildProcessMetric(nil), s.lastSnap.TopChildren...)
		}
		return &cp
	}

	probeCtx, cancel := context.WithTimeout(ctx, osProbeTimeout)
	defer cancel()

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	var lastPauseUs uint64
	if ms.NumGC > 0 {
		lastPauseUs = ms.PauseNs[(ms.NumGC+255)%256] / 1000
	}

	var memLimit int64
	if lim := debug.SetMemoryLimit(-1); lim > 0 && lim < math.MaxInt64 {
		memLimit = lim
	}

	osInfo := s.platform.probeOS(probeCtx, s.pid)

	// Process CPU % from monotonic CPU time delta (with ps fallback if baseline is stale).
	procCPUPct := 0.0
	if curNS, ok := readProcessCPUTimeNS(); ok {
		if s.hasPrevCPU {
			wallDelta := now.Sub(s.prevWall)
			cpuDelta := curNS - s.prevProcNS
			if wallDelta >= 50*time.Millisecond && cpuDelta >= 0 {
				if wallDelta > staleDeltaWindow && osInfo.processCPUPctHint != nil {
					procCPUPct = *osInfo.processCPUPctHint
				} else {
					pct := (float64(cpuDelta) / float64(wallDelta.Nanoseconds())) * 100.0
					maxPct := float64(runtime.NumCPU()) * 100.0
					if pct < 0 {
						pct = 0
					}
					if maxPct > 0 && pct > maxPct {
						pct = maxPct
					}
					procCPUPct = round1(pct)
				}
			} else if osInfo.processCPUPctHint != nil {
				procCPUPct = *osInfo.processCPUPctHint
			}
		} else if osInfo.processCPUPctHint != nil {
			procCPUPct = *osInfo.processCPUPctHint
		}
		s.prevWall = now
		s.prevProcNS = curNS
		s.hasPrevCPU = true
	} else if osInfo.processCPUPctHint != nil {
		procCPUPct = *osInfo.processCPUPctHint
	}

	rss := osInfo.processRSSBytes
	if rss == 0 {
		// Safe fallback when OS RSS cannot be queried (e.g. restricted sandbox)
		rss = ms.Sys
	}

	uptime := int64(now.Sub(s.startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}

	snap := &Snapshot{
		TimestampMs:       now.UnixMilli(),
		PID:               s.pid,
		Hostname:          s.hostname,
		OS:                runtime.GOOS,
		Arch:              runtime.GOARCH,
		GoVersion:         runtime.Version(),
		UptimeSec:         uptime,
		CPUCores:          runtime.NumCPU(),
		ProcessCPUPct:     round1(procCPUPct),
		ProcessRSSBytes:   rss,
		OpenFDs:           osInfo.openFDs,
		ChildProcessCount: osInfo.childCount,
		ChildRSSBytes:     osInfo.childRSSBytes,
		ChildCPUPct:       round1(osInfo.childCPUPct),
		TopChildren:       osInfo.topChildren,
		GoHeapAllocBytes:  ms.HeapAlloc,
		GoHeapInuseBytes:  ms.HeapInuse,
		GoHeapSysBytes:    ms.HeapSys,
		GoStackInuseBytes: ms.StackInuse,
		GoSysBytes:        ms.Sys,
		GoMemLimitBytes:   memLimit,
		Goroutines:        runtime.NumGoroutine(),
		NumGC:             ms.NumGC,
		LastGCPauseUs:     lastPauseUs,
		HostCPUPct:        osInfo.hostCPUPct,
		HostMemTotalBytes: osInfo.hostMemTotalBytes,
		HostMemUsedBytes:  osInfo.hostMemUsedBytes,
		HostMemAvailBytes: osInfo.hostMemAvailBytes,
		HostLoad1:         osInfo.hostLoad1,
		HostLoad5:         osInfo.hostLoad5,
		HostLoad15:        osInfo.hostLoad15,
	}

	cp := *snap
	if len(snap.TopChildren) > 0 {
		cp.TopChildren = append([]ChildProcessMetric(nil), snap.TopChildren...)
	}
	s.lastSnap = &cp
	s.lastSnapAt = now
	return snap
}

func round1(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return math.Round(v*100) / 100
}

func floatPtr(v float64) *float64 {
	return &v
}
