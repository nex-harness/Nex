//go:build darwin && !ios

package sysmetrics

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type platformState struct{}

func (p *platformState) init() {}

func readProcessCPUTimeNS() (int64, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	total := ru.Utime.Nano() + ru.Stime.Nano()
	return total, true
}

func (p *platformState) probeOS(ctx context.Context, selfPID int) osSample {
	var out osSample

	// 1. Open file descriptors (pure Go /dev/fd scan)
	if entries, err := os.ReadDir("/dev/fd"); err == nil {
		// Subtract 1 for the directory handle opened by os.ReadDir itself.
		n := len(entries)
		if n > 0 {
			n--
		}
		out.openFDs = n
	}

	// 2. Host total RAM via pure sysctl syscall
	if memBytes, err := unix.SysctlUint64("hw.memsize"); err == nil && memBytes > 0 {
		out.hostMemTotalBytes = memBytes
	}

	// 3. Host load averages via pure sysctl syscall
	if raw, err := unix.SysctlRaw("vm.loadavg"); err == nil {
		if l1, l5, l15, ok := parseDarwinLoadAvgRaw(raw); ok {
			out.hostLoad1 = floatPtr(round2(l1))
			out.hostLoad5 = floatPtr(round2(l5))
			out.hostLoad15 = floatPtr(round2(l15))
		}
	}

	// 4. Host memory used/available via vm_stat
	if out.hostMemTotalBytes > 0 {
		if vmOut, err := runCmd(ctx, "vm_stat"); err == nil {
			if used, avail, ok := parseDarwinVMStat(vmOut, out.hostMemTotalBytes); ok {
				out.hostMemUsedBytes = used
				out.hostMemAvailBytes = avail
			}
		}
	}

	// 5. Process RSS, descendant process tree, and host CPU % via a single fast `ps` call
	if psOut, err := runCmd(ctx, "ps", "-ax", "-o", "pid=,ppid=,rss=,pcpu=,comm="); err == nil {
		parsed := parseDarwinPS(psOut, selfPID, runtime.NumCPU())
		out.processRSSBytes = parsed.selfRSSBytes
		out.processCPUPctHint = parsed.selfCPUPct
		out.childCount = parsed.childCount
		out.childRSSBytes = parsed.childRSSBytes
		out.childCPUPct = parsed.childCPUPct
		out.topChildren = parsed.topChildren
		out.hostCPUPct = parsed.hostCPUPct
	}

	return out
}

func runCmd(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// parseDarwinLoadAvgRaw decodes macOS `struct loadavg { uint32 ldavg[3]; uint32 pad; int64 fscale; }` (little-endian arm64/amd64).
func parseDarwinLoadAvgRaw(raw []byte) (float64, float64, float64, bool) {
	if len(raw) < 24 {
		return 0, 0, 0, false
	}
	l0 := binary.LittleEndian.Uint32(raw[0:4])
	l1 := binary.LittleEndian.Uint32(raw[4:8])
	l2 := binary.LittleEndian.Uint32(raw[8:12])
	scale := binary.LittleEndian.Uint64(raw[16:24])
	if scale == 0 {
		// Fallback for 32-bit layout where fscale sits at offset 12
		scale = uint64(binary.LittleEndian.Uint32(raw[12:16]))
	}
	if scale == 0 {
		return 0, 0, 0, false
	}
	f := float64(scale)
	return float64(l0) / f, float64(l1) / f, float64(l2) / f, true
}

// parseDarwinVMStat computes Activity-Monitor-style used/available bytes from `vm_stat` output.
func parseDarwinVMStat(raw string, totalBytes uint64) (usedBytes uint64, availBytes uint64, ok bool) {
	pageSize := uint64(os.Getpagesize())
	if pageSize == 0 {
		pageSize = 4096
	}
	counts := make(map[string]uint64, 16)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "page size of ") {
			idx := strings.Index(line, "page size of ")
			rest := line[idx+len("page size of "):]
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				if ps, err := strconv.ParseUint(fields[0], 10, 64); err == nil && ps > 0 {
					pageSize = ps
				}
			}
			continue
		}
		key, valStr, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		valStr = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(valStr), "."))
		v, err := strconv.ParseUint(valStr, 10, 64)
		if err != nil {
			continue
		}
		counts[strings.TrimSpace(key)] = v
	}
	if len(counts) == 0 {
		return 0, 0, false
	}

	wired := counts["Pages wired down"]
	compressed := counts["Pages occupied by compressor"]
	var appPages uint64
	if anon, hasAnon := counts["Anonymous pages"]; hasAnon {
		purgeable := counts["Pages purgeable"]
		if anon > purgeable {
			appPages = anon - purgeable
		}
	} else {
		appPages = counts["Pages active"]
	}

	used := (appPages + wired + compressed) * pageSize
	if used > totalBytes {
		used = totalBytes
	}
	avail := totalBytes - used
	return used, avail, true
}

type psParseResult struct {
	selfRSSBytes  uint64
	selfCPUPct    *float64
	childCount    int
	childRSSBytes uint64
	childCPUPct   float64
	topChildren   []ChildProcessMetric
	hostCPUPct    *float64
}

type psRow struct {
	pid      int
	ppid     int
	rssBytes uint64
	cpuPct   float64
	name     string
}

func parseDarwinPS(raw string, selfPID int, cpuCores int) psParseResult {
	var res psParseResult
	rowsByPID := make(map[int]psRow, 256)
	childrenByPPID := make(map[int][]int, 128)
	var totalCPU float64
	parsedAny := false

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		rssKB, err3 := strconv.ParseUint(fields[2], 10, 64)
		pcpu, err4 := strconv.ParseFloat(fields[3], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		parsedAny = true
		comm := strings.Join(fields[4:], " ")
		name := filepath.Base(strings.TrimSpace(comm))
		if name == "" || name == "." || name == "/" {
			name = comm
		}
		row := psRow{
			pid:      pid,
			ppid:     ppid,
			rssBytes: rssKB * 1024,
			cpuPct:   pcpu,
			name:     name,
		}
		rowsByPID[pid] = row
		childrenByPPID[ppid] = append(childrenByPPID[ppid], pid)
		totalCPU += pcpu
	}

	if !parsedAny {
		return res
	}

	if self, ok := rowsByPID[selfPID]; ok {
		res.selfRSSBytes = self.rssBytes
		res.selfCPUPct = floatPtr(round1(self.cpuPct))
	}

	if cpuCores > 0 {
		hostPct := totalCPU / float64(cpuCores)
		if hostPct < 0 {
			hostPct = 0
		}
		if hostPct > 100 {
			hostPct = 100
		}
		res.hostCPUPct = floatPtr(round1(hostPct))
	}

	// BFS descendant tree of selfPID (excluding the short-lived `ps` helper itself).
	visited := map[int]bool{selfPID: true}
	queue := append([]int(nil), childrenByPPID[selfPID]...)
	var descendants []ChildProcessMetric
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		row, ok := rowsByPID[cur]
		if !ok {
			continue
		}
		// Skip our own transient `ps` probe command.
		if row.ppid == selfPID && row.name == "ps" {
			continue
		}
		res.childCount++
		res.childRSSBytes += row.rssBytes
		res.childCPUPct += row.cpuPct
		descendants = append(descendants, ChildProcessMetric{
			PID:      row.pid,
			Name:     row.name,
			RSSBytes: row.rssBytes,
			CPUPct:   round1(row.cpuPct),
		})
		for _, childPID := range childrenByPPID[cur] {
			if !visited[childPID] {
				queue = append(queue, childPID)
			}
		}
	}

	sort.Slice(descendants, func(i, j int) bool {
		if descendants[i].RSSBytes != descendants[j].RSSBytes {
			return descendants[i].RSSBytes > descendants[j].RSSBytes
		}
		return descendants[i].CPUPct > descendants[j].CPUPct
	})
	if len(descendants) > maxTopChildren {
		descendants = descendants[:maxTopChildren]
	}
	res.topChildren = descendants
	return res
}
