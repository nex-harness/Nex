package store

import (
	"context"
	"testing"
)

func TestSSHTargets_ConnectionModeAndReverseDialTargetsCRUD(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// 1. SSHTarget with server_to_runner mode
	saved, err := st.UpsertSSHTarget(ctx, SSHTargetRecord{
		Name:             "corp-gpu-1",
		Host:             "10.10.2.88",
		Username:         "ops",
		ConnectionMode:   "server_to_runner",
		RunnerListenPort: 18095,
		DialHostOverride: "10.10.9.88",
	})
	if err != nil {
		t.Fatalf("UpsertSSHTarget: %v", err)
	}
	if saved.ConnectionMode != "server_to_runner" || saved.RunnerListenPort != 18095 || saved.DialHostOverride != "10.10.9.88" || saved.UseRelay {
		t.Fatalf("unexpected saved ssh target: %+v", saved)
	}

	got, err := st.GetSSHTarget(ctx, saved.ID)
	if err != nil {
		t.Fatalf("GetSSHTarget: %v", err)
	}
	if got.ConnectionMode != "server_to_runner" || got.RunnerListenPort != 18095 || got.DialHostOverride != "10.10.9.88" {
		t.Fatalf("unexpected loaded ssh target: %+v", got)
	}

	// 2. Legacy UseRelay compatibility normalizes to connection_mode = "relay"
	relayRec, err := st.UpsertSSHTarget(ctx, SSHTargetRecord{
		Name:     "relay-box",
		Host:     "10.10.2.99",
		UseRelay: true,
		RelayURL: "https://relay.example.com/",
	})
	if err != nil {
		t.Fatalf("UpsertSSHTarget relay: %v", err)
	}
	if relayRec.ConnectionMode != "relay" || !relayRec.UseRelay || relayRec.RelayURL != "https://relay.example.com" || relayRec.RunnerListenPort != 18090 {
		t.Fatalf("unexpected relay ssh target: %+v", relayRec)
	}

	// 3. ReverseDialTarget CRUD + TOFU pin
	rdt, err := st.UpsertReverseDialTarget(ctx, ReverseDialTargetRecord{
		Name:        "corp-gpu-1",
		RunnerID:    "run_corp_gpu_1",
		SSHTargetID: saved.ID,
		DialAddr:    "10.10.9.88:18095",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("UpsertReverseDialTarget: %v", err)
	}
	if rdt.ID == "" || rdt.LastStatus != "idle" || !rdt.Enabled {
		t.Fatalf("unexpected reverse dial target: %+v", rdt)
	}

	if err := st.PinReverseDialTargetIdentity(ctx, rdt.ID, "run_corp_gpu_1", "AABBCC"); err != nil {
		t.Fatalf("PinReverseDialTargetIdentity: %v", err)
	}
	// Second pin must NOT overwrite existing expected_fp
	if err := st.PinReverseDialTargetIdentity(ctx, rdt.ID, "run_corp_gpu_1", "112233"); err != nil {
		t.Fatalf("PinReverseDialTargetIdentity second: %v", err)
	}
	bySSH, err := st.GetReverseDialTargetBySSHTarget(ctx, saved.ID)
	if err != nil || bySSH == nil {
		t.Fatalf("GetReverseDialTargetBySSHTarget: %v", err)
	}
	if bySSH.ExpectedFP != "aabbcc" {
		t.Fatalf("expected pinned fp aabbcc, got %q", bySSH.ExpectedFP)
	}

	if err := st.UpdateReverseDialTargetStatus(ctx, rdt.ID, "connected", "", 123456789); err != nil {
		t.Fatalf("UpdateReverseDialTargetStatus: %v", err)
	}
	list, err := st.ListReverseDialTargets(ctx)
	if err != nil || len(list) != 1 || list[0].LastStatus != "connected" || list[0].LastConnectedAt != 123456789 {
		t.Fatalf("unexpected ListReverseDialTargets: %+v err=%v", list, err)
	}

	if err := st.DeleteReverseDialTargetsBySSHTarget(ctx, saved.ID); err != nil {
		t.Fatalf("DeleteReverseDialTargetsBySSHTarget: %v", err)
	}
	list, _ = st.ListReverseDialTargets(ctx)
	if len(list) != 0 {
		t.Fatalf("expected 0 reverse dial targets after delete by ssh_target_id, got %d", len(list))
	}
}
