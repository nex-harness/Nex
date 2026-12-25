//go:build darwin && !ios

package sysmetrics

import (
	"encoding/binary"
	"testing"
)

func TestParseDarwinVMStat(t *testing.T) {
	sample := `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                    12992.
Pages active:                                 197301.
Pages wired down:                             244032.
Pages purgeable:                                2223.
Anonymous pages:                              253529.
Pages occupied by compressor:                 364386.
`
	total := uint64(32) << 30 // 32 GiB
	used, avail, ok := parseDarwinVMStat(sample, total)
	if !ok {
		t.Fatal("expected ok=true")
	}
	wantUsed := (253529 - 2223 + 244032 + 364386) * uint64(16384)
	if used != wantUsed {
		t.Fatalf("used=%d, want %d", used, wantUsed)
	}
	if avail != total-wantUsed {
		t.Fatalf("avail=%d, want %d", avail, total-wantUsed)
	}
}

func TestParseDarwinLoadAvgRaw(t *testing.T) {
	buf := make([]byte, 24)
	binary.LittleEndian.PutUint32(buf[0:4], 4096) // 2.0
	binary.LittleEndian.PutUint32(buf[4:8], 2048) // 1.0
	binary.LittleEndian.PutUint32(buf[8:12], 1024) // 0.5
	binary.LittleEndian.PutUint64(buf[16:24], 2048)

	l1, l5, l15, ok := parseDarwinLoadAvgRaw(buf)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if l1 != 2.0 || l5 != 1.0 || l15 != 0.5 {
		t.Fatalf("got %.2f %.2f %.2f, want 2.0 1.0 0.5", l1, l5, l15)
	}
}

func TestParseDarwinPS(t *testing.T) {
	psOut := `
  100     1   51200   4.5 /usr/local/bin/nex-runner
  200   100  102400  12.0 /usr/local/bin/node
  201   200   20480   1.5 /usr/local/bin/chrome-helper
  202   100    1024   0.1 ps
  300     1   64000   6.0 /sbin/other
`
	res := parseDarwinPS(psOut, 100, 4)
	if res.selfRSSBytes != 51200*1024 {
		t.Fatalf("selfRSSBytes=%d, want %d", res.selfRSSBytes, 51200*1024)
	}
	if res.selfCPUPct == nil || *res.selfCPUPct != 4.5 {
		t.Fatalf("unexpected selfCPUPct: %v", res.selfCPUPct)
	}
	// Should include pid 200 and grandchild 201, excluding direct `ps` (202).
	if res.childCount != 2 {
		t.Fatalf("childCount=%d, want 2", res.childCount)
	}
	if res.childRSSBytes != (102400+20480)*1024 {
		t.Fatalf("childRSSBytes=%d, want %d", res.childRSSBytes, (102400+20480)*1024)
	}
	if len(res.topChildren) != 2 || res.topChildren[0].PID != 200 || res.topChildren[0].Name != "node" {
		t.Fatalf("unexpected topChildren: %+v", res.topChildren)
	}
	if res.hostCPUPct == nil || *res.hostCPUPct <= 0 {
		t.Fatalf("expected positive hostCPUPct, got %v", res.hostCPUPct)
	}
}
