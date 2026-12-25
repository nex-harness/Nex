//go:build windows

package sysmetrics

import (
	"context"
	"sort"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemTimes       = modKernel32.NewProc("GetSystemTimes")
	procGetProcessHandleCnt  = modKernel32.NewProc("GetProcessHandleCount")

	modPsapi                 = windows.NewLazySystemDLL("psapi.dll")
	procGetProcessMemoryInfo = modPsapi.NewProc("GetProcessMemoryInfo")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

type platformState struct {
	prevHostTotal uint64
	prevHostIdle  uint64
	hasPrevHost   bool

	prevChildNS   map[int]int64
	prevChildWall time.Time
}

func (p *platformState) init() {
	if total, idle, ok := readWinSystemTimes(); ok {
		p.prevHostTotal = total
		p.prevHostIdle = idle
		p.hasPrevHost = true
	}
}

func filetimeToU64(ft windows.Filetime) uint64 {
	return (uint64(ft.HighDateTime) << 32) | uint64(ft.LowDateTime)
}

func readProcessCPUTimeNS() (int64, bool) {
	return readHandleCPUTimeNS(windows.CurrentProcess())
}

func readHandleCPUTimeNS(h windows.Handle) (int64, bool) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, false
	}
	// FILETIME units are 100-nanosecond intervals.
	ticks := filetimeToU64(kernel) + filetimeToU64(user)
	return int64(ticks) * 100, true
}

func readHandleRSSBytes(h windows.Handle) (uint64, bool) {
	var pmc processMemoryCounters
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	r1, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB))
	if r1 == 0 {
		return 0, false
	}
	return uint64(pmc.WorkingSetSize), true
}

func readWinSystemTimes() (total uint64, idle uint64, ok bool) {
	var idleFT, kernelFT, userFT windows.Filetime
	r1, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idleFT)),
		uintptr(unsafe.Pointer(&kernelFT)),
		uintptr(unsafe.Pointer(&userFT)),
	)
	if r1 == 0 {
		return 0, 0, false
	}
	idle = filetimeToU64(idleFT)
	// On Windows, kernelFT already includes idleFT.
	total = filetimeToU64(kernelFT) + filetimeToU64(userFT)
	return total, idle, total > 0
}

func (p *platformState) probeOS(_ context.Context, selfPID int) osSample {
	var out osSample

	// 1. Self RSS
	if rss, ok := readHandleRSSBytes(windows.CurrentProcess()); ok {
		out.processRSSBytes = rss
	}

	// 2. Open handles
	var handles uint32
	if r1, _, _ := procGetProcessHandleCnt.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&handles))); r1 != 0 {
		out.openFDs = int(handles)
	}

	// 3. Host memory
	var mem memoryStatusEx
	mem.Length = uint32(unsafe.Sizeof(mem))
	if r1, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem))); r1 != 0 && mem.TotalPhys > 0 {
		out.hostMemTotalBytes = mem.TotalPhys
		out.hostMemAvailBytes = mem.AvailPhys
		if mem.TotalPhys >= mem.AvailPhys {
			out.hostMemUsedBytes = mem.TotalPhys - mem.AvailPhys
		}
	}

	// 4. Host CPU %
	if total, idle, ok := readWinSystemTimes(); ok {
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

	// 5. Descendant processes via Toolhelp32 snapshot
	p.probeWinChildren(selfPID, &out)
	return out
}

func (p *platformState) probeWinChildren(selfPID int, out *osSample) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return
	}

	names := make(map[int]string, 128)
	childrenByPPID := make(map[int][]int, 64)
	for {
		pid := int(entry.ProcessID)
		ppid := int(entry.ParentProcessID)
		names[pid] = windows.UTF16ToString(entry.ExeFile[:])
		childrenByPPID[ppid] = append(childrenByPPID[ppid], pid)
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}

	now := time.Now()
	wallNS := now.Sub(p.prevChildWall).Nanoseconds()
	nextNS := make(map[int]int64)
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
		var rss uint64
		var cpuPct float64
		if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cur)); err == nil {
			if r, ok := readHandleRSSBytes(h); ok {
				rss = r
			}
			if curNS, ok := readHandleCPUTimeNS(h); ok {
				nextNS[cur] = curNS
				if wallNS >= 50_000_000 && p.prevChildNS != nil {
					if prev, exists := p.prevChildNS[cur]; exists && curNS >= prev {
						cpuPct = (float64(curNS-prev) / float64(wallNS)) * 100.0
					}
				}
			}
			_ = windows.CloseHandle(h)
		}
		out.childCount++
		out.childRSSBytes += rss
		out.childCPUPct += cpuPct
		descendants = append(descendants, ChildProcessMetric{
			PID:      cur,
			Name:     names[cur],
			RSSBytes: rss,
			CPUPct:   round1(cpuPct),
		})
		for _, childPID := range childrenByPPID[cur] {
			if !visited[childPID] {
				queue = append(queue, childPID)
			}
		}
	}

	p.prevChildNS = nextNS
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
