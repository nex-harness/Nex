//go:build linux && !android

package sysmetrics

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type platformState struct {
	prevHostTotal uint64
	prevHostIdle  uint64
	hasPrevHost   bool

	prevChildTicks map[int]uint64
	prevChildWall  time.Time
}

func (p *platformState) init() {
	if raw, err := os.ReadFile("/proc/stat"); err == nil {
		if total, idle, ok := parseLinuxProcStat(string(raw)); ok {
			p.prevHostTotal = total
			p.prevHostIdle = idle
			p.hasPrevHost = true
		}
	}
}

func readProcessCPUTimeNS() (int64, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	total := ru.Utime.Nano() + ru.Stime.Nano()
	return total, true
}

func (p *platformState) probeOS(_ context.Context, selfPID int) osSample {
	var out osSample
	pageSize := uint64(os.Getpagesize())
	if pageSize == 0 {
		pageSize = 4096
	}

	// 1. Process RSS from /proc/self/statm
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) >= 2 {
			if rssPages, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				out.processRSSBytes = rssPages * pageSize
			}
		}
	}

	// 2. Open FDs from /proc/self/fd
	if entries, err := os.ReadDir("/proc/self/fd"); err == nil {
		n := len(entries)
		if n > 0 {
			n--
		}
		out.openFDs = n
	}

	// 3. Host memory from /proc/meminfo
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		if total, used, avail, ok := parseLinuxMeminfo(string(raw)); ok {
			out.hostMemTotalBytes = total
			out.hostMemUsedBytes = used
			out.hostMemAvailBytes = avail
		}
	}

	// 4. Host load average from /proc/loadavg
	if raw, err := os.ReadFile("/proc/loadavg"); err == nil {
		if l1, l5, l15, ok := parseLinuxLoadAvg(string(raw)); ok {
			out.hostLoad1 = floatPtr(round2(l1))
			out.hostLoad5 = floatPtr(round2(l5))
			out.hostLoad15 = floatPtr(round2(l15))
		}
	}

	// 5. Host CPU % from /proc/stat delta
	if raw, err := os.ReadFile("/proc/stat"); err == nil {
		if total, idle, ok := parseLinuxProcStat(string(raw)); ok {
			if p.hasPrevHost && total > p.prevHostTotal {
				dTotal := float64(total - p.prevHostTotal)
				dIdle := float64(0)
				if idle >= p.prevHostIdle {
					dIdle = float64(idle - p.prevHostIdle)
				}
				pct := ((dTotal - dIdle) / dTotal) * 100.0
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				out.hostCPUPct = floatPtr(round1(pct))
			}
			p.prevHostTotal = total
			p.prevHostIdle = idle
			p.hasPrevHost = true
		}
	}

	// 6. Descendant processes via /proc/<pid>/stat
	p.probeLinuxChildren(selfPID, pageSize, &out)
	return out
}

type linuxProcInfo struct {
	pid      int
	ppid     int
	name     string
	rssBytes uint64
	cpuTicks uint64
}

func (p *platformState) probeLinuxChildren(selfPID int, pageSize uint64, out *osSample) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	now := time.Now()
	procs := make(map[int]linuxProcInfo, 128)
	childrenByPPID := make(map[int][]int, 64)

	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", ent.Name(), "stat"))
		if err != nil {
			continue
		}
		info, ok := parseLinuxProcPIDStat(string(raw), pid, pageSize)
		if !ok {
			continue
		}
		procs[pid] = info
		childrenByPPID[info.ppid] = append(childrenByPPID[info.ppid], pid)
	}

	visited := map[int]bool{selfPID: true}
	queue := append([]int(nil), childrenByPPID[selfPID]...)
	nextTicks := make(map[int]uint64)
	wallSec := now.Sub(p.prevChildWall).Seconds()
	const userHz = 100.0 // Standard Linux USER_HZ (sysconf(_SC_CLK_TCK))

	var descendants []ChildProcessMetric
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		info, ok := procs[cur]
		if !ok {
			continue
		}
		nextTicks[cur] = info.cpuTicks
		cpuPct := 0.0
		if wallSec >= 0.05 && p.prevChildTicks != nil {
			if prev, exists := p.prevChildTicks[cur]; exists && info.cpuTicks >= prev {
				cpuSec := float64(info.cpuTicks-prev) / userHz
				cpuPct = (cpuSec / wallSec) * 100.0
			}
		}
		out.childCount++
		out.childRSSBytes += info.rssBytes
		out.childCPUPct += cpuPct
		descendants = append(descendants, ChildProcessMetric{
			PID:      info.pid,
			Name:     info.name,
			RSSBytes: info.rssBytes,
			CPUPct:   round1(cpuPct),
		})
		for _, childPID := range childrenByPPID[cur] {
			if !visited[childPID] {
				queue = append(queue, childPID)
			}
		}
	}

	p.prevChildTicks = nextTicks
	p.prevChildWall = now

	sort.Slice(descendants, func(i, j int) bool {
		if descendants[i].RSSBytes != descendants[j].RSSBytes {
			return descendants[i].RSSBytes > descendants[j].RSSBytes
		}
		return descendants[i].CPUPct > descendants[j].CPUPct
	})
	if len(descendants) > maxTopChildren {
		descendants = descendants[:maxTopChildren]
	}
	out.topChildren = descendants
}

func parseLinuxProcPIDStat(raw string, pid int, pageSize uint64) (linuxProcInfo, bool) {
	openParen := strings.IndexByte(raw, '(')
	closeParen := strings.LastIndexByte(raw, ')')
	if openParen < 0 || closeParen <= openParen || closeParen+2 >= len(raw) {
		return linuxProcInfo{}, false
	}
	name := raw[openParen+1 : closeParen]
	rest := strings.Fields(raw[closeParen+2:])
	// rest[0]=state, rest[1]=ppid, rest[11]=utime, rest[12]=stime, rest[21]=rss
	if len(rest) < 22 {
		return linuxProcInfo{}, false
	}
	ppid, err1 := strconv.Atoi(rest[1])
	utime, err2 := strconv.ParseUint(rest[11], 10, 64)
	stime, err3 := strconv.ParseUint(rest[12], 10, 64)
	rssPages, err4 := strconv.ParseInt(rest[21], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return linuxProcInfo{}, false
	}
	if rssPages < 0 {
		rssPages = 0
	}
	return linuxProcInfo{
		pid:      pid,
		ppid:     ppid,
		name:     name,
		rssBytes: uint64(rssPages) * pageSize,
		cpuTicks: utime + stime,
	}, true
}

func parseLinuxMeminfo(raw string) (totalBytes, usedBytes, availBytes uint64, ok bool) {
	var totalKB, availKB, freeKB, buffersKB, cachedKB uint64
	hasAvail := false
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = val
		case "MemAvailable:":
			availKB = val
			hasAvail = true
		case "MemFree:":
			freeKB = val
		case "Buffers:":
			buffersKB = val
		case "Cached:":
			cachedKB = val
		}
	}
	if totalKB == 0 {
		return 0, 0, 0, false
	}
	if !hasAvail {
		availKB = freeKB + buffersKB + cachedKB
	}
	if availKB > totalKB {
		availKB = totalKB
	}
	totalBytes = totalKB * 1024
	availBytes = availKB * 1024
	usedBytes = totalBytes - availBytes
	return totalBytes, usedBytes, availBytes, true
}

func parseLinuxLoadAvg(raw string) (float64, float64, float64, bool) {
	fields := strings.Fields(raw)
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	l1, err1 := strconv.ParseFloat(fields[0], 64)
	l5, err2 := strconv.ParseFloat(fields[1], 64)
	l15, err3 := strconv.ParseFloat(fields[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return l1, l5, l15, true
}

func parseLinuxProcStat(raw string) (total uint64, idle uint64, ok bool) {
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return 0, 0, false
		}
		for i := 1; i < len(fields); i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				continue
			}
			total += v
			// idle (index 4) + iowait (index 5)
			if i == 4 || i == 5 {
				idle += v
			}
		}
		return total, idle, total > 0
	}
	return 0, 0, false
}
