//go:build (!darwin && !linux && !windows) || ios || android

package sysmetrics

import "context"

type platformState struct{}

func (p *platformState) init() {}

func readProcessCPUTimeNS() (int64, bool) {
	return 0, false
}

func (p *platformState) probeOS(_ context.Context, _ int) osSample {
	return osSample{}
}
