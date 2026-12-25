package sysmetrics

import (
	"context"
	"os"
	"runtime"
	"testing"
)

func TestSamplerSampleAndTriggerGC(t *testing.T) {
	s := NewSampler()
	snap := s.Sample(context.Background())
	if snap == nil {
		t.Fatal("expected non-nil snapshot")
	}
	if snap.PID != os.Getpid() {
		t.Fatalf("expected PID %d, got %d", os.Getpid(), snap.PID)
	}
	if snap.OS != runtime.GOOS || snap.Arch != runtime.GOARCH {
		t.Fatalf("unexpected os/arch: %s/%s", snap.OS, snap.Arch)
	}
	if snap.CPUCores <= 0 {
		t.Fatalf("expected CPUCores > 0, got %d", snap.CPUCores)
	}
	if snap.Goroutines <= 0 {
		t.Fatalf("expected Goroutines > 0, got %d", snap.Goroutines)
	}
	if snap.ProcessRSSBytes == 0 {
		t.Fatalf("expected ProcessRSSBytes > 0")
	}
	if snap.GoHeapAllocBytes == 0 {
		t.Fatalf("expected GoHeapAllocBytes > 0")
	}

	gcSnap := s.TriggerGC(context.Background())
	if gcSnap == nil {
		t.Fatal("expected non-nil snapshot from TriggerGC")
	}
	if gcSnap.NumGC < snap.NumGC {
		t.Fatalf("expected NumGC to be >= %d, got %d", snap.NumGC, gcSnap.NumGC)
	}
}
