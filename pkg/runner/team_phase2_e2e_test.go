package runner

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/subagent"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/server"
	"github.com/nex-harness/nex/pkg/store"
)

func TestCrossRunnerPhase2SyncArtifactAndPatchE2E(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	srvStore, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()
	_ = srvStore.UpsertRunner(ctx, store.RunnerRecord{ID: "run_src", Name: "MacDev", AuthToken: "tok-phase2-test"})
	_ = srvStore.UpsertRunner(ctx, store.RunnerRecord{ID: "run_dst", Name: "WinBuild", AuthToken: "tok-phase2-test"})

	cpServer, err := server.New(server.Config{Store: srvStore})
	if err != nil {
		t.Fatal(err)
	}
	defer cpServer.Close()
	httpSrv := httptest.NewServer(cpServer.Handler())
	defer httpSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http") + "/ws/runner"

	// Source workspace with committed base + dirty uncommitted file + .env secret (must NOT sync!)
	wsSrc := t.TempDir()
	_, _ = exec.Command("git", "init", "-q", wsSrc).CombinedOutput()
	_ = os.WriteFile(filepath.Join(wsSrc, "main.go"), []byte("package main\nconst msg = \"v1\"\n"), 0o644)
	_ = exec.Command("git", "-C", wsSrc, "add", "main.go").Run()
	_ = exec.Command("git", "-C", wsSrc, "-c", "user.name=Test", "-c", "user.email=test@nex.local", "commit", "-m", "init").Run()
	_ = os.WriteFile(filepath.Join(wsSrc, "dirty_feature.go"), []byte("package main\nfunc DirtyFeature() string { return \"synced-dirty\" }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wsSrc, ".env"), []byte("SECRET_KEY=topsecret"), 0o600)

	outsideSecret := filepath.Join(t.TempDir(), "escape.txt")
	_ = os.WriteFile(outsideSecret, []byte("outside-host-secret"), 0o644)

	var mu sync.Mutex
	stepB := 0
	var sandboxErr string

	provB := &teamBehaviorProvider{
		handler: func(_ context.Context, req *ai.StreamRequest) (string, []ai.ContentBlock, error) {
			mu.Lock()
			s := stepB
			stepB++
			mu.Unlock()

			switch s {
			case 0:
				// Verify sandbox blocks path escape outside slot, AND create a valid screenshot + code fix!
				return "", []ai.ContentBlock{
					ai.ToolCallBlock("c_write_fix", "write", json.RawMessage(`{"file_path":"win_fix.go","content":"package main\nfunc WinFix() bool { return true }\n"}`)),
					ai.ToolCallBlock("c_write_art", "write", json.RawMessage(`{"file_path":"out/smoke.png","content":"FAKEPNG"}`)),
					ai.ToolCallBlock("c_pub_escape", "publish_artifact", json.RawMessage(`{"path":"`+strings.ReplaceAll(outsideSecret, `\`, `\\`)+`","kind":"log"}`)),
					ai.ToolCallBlock("c_pub_ok", "publish_artifact", json.RawMessage(`{"path":"out/smoke.png","name":"smoke.png","kind":"screenshot"}`)),
				}, nil
			default:
				if req != nil {
					for _, m := range req.Messages {
						if strings.Contains(m.PlainText(), "escapes workspace sandbox") {
							mu.Lock()
							sandboxErr = m.PlainText()
							mu.Unlock()
						}
					}
				}
				return "Phase 2 build & smoke succeeded", nil, nil
			}
		},
	}
	provA := &teamBehaviorProvider{
		handler: func(_ context.Context, _ *ai.StreamRequest) (string, []ai.ContentBlock, error) {
			return "ok", nil, nil
		},
	}

	startRunner := func(id, wsDir string, prov ai.Provider) (*Node, *DefaultRuntimeWiring) {
		n, err := NewNode(Config{
			RunnerID:         id,
			Name:             id,
			AuthToken:        "tok-phase2-test",
			ServerWSURL:      wsURL,
			DataDir:          t.TempDir(),
			WorkspaceDefault: wsDir,
			ProviderOverride: prov,
		})
		if err != nil {
			t.Fatal(err)
		}
		w := AttachDefaultSubsystems(n)
		go n.StartConnectLoop(ctx)
		return n, w
	}

	nodeA, wiringA := startRunner("run_src", wsSrc, provA)
	defer nodeA.Close()
	defer wiringA.Close()
	nodeB, wiringB := startRunner("run_dst", t.TempDir(), provB)
	defer nodeB.Close()
	defer wiringB.Close()

	for i := 0; i < 200 && (!nodeA.IsOnline() || !nodeB.IsOnline()); i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if !nodeA.IsOnline() || !nodeB.IsOnline() {
		t.Fatal("runners failed to connect")
	}

	_, _ = srvStore.CreateOrUpdateSession(ctx, store.SessionRecord{ID: "sess_p2_parent", RunnerID: "run_src", Title: "P2"})
	_, _ = nodeA.store.CreateOrUpdateSession(ctx, store.SessionRecord{ID: "sess_p2_parent", RunnerID: "run_src", PermissionMode: "full_access", Title: "P2"})

	out, err := wiringA.subMgr.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: "sess_p2_parent",
		TargetRunnerID:  "run_dst",
		AgentType:       "worker",
		SyncMode:        "auto",
		Prompt:          "Build and smoke check synced dirty code",
		RunInBackground: false,
		WorkDir:         wsSrc,
	})
	if err != nil {
		t.Fatalf("Phase 2 remote spawn failed: %v", err)
	}

	// 1. Check artifact & patch included in returned output!
	if !strings.Contains(out, "[Remote Artifacts]") || !strings.Contains(out, "smoke.png") || !strings.Contains(out, "/api/artifacts/") {
		t.Fatalf("expected artifact section in output, got:\n%s", out)
	}
	if !strings.Contains(out, "[Remote Patch ") || !strings.Contains(out, "win_fix.go") {
		t.Fatalf("expected remote patch summary & diff in output, got:\n%s", out)
	}
	mu.Lock()
	gotSandboxErr := sandboxErr
	mu.Unlock()
	if gotSandboxErr == "" {
		t.Fatal("expected publish_artifact path sandbox violation for outside file")
	}

	// 2. Check target Runner B's slot directory has dirty_feature.go and NO .env
	slotMatches, _ := filepath.Glob(filepath.Join(nodeB.DataDir(), "teamwork-slots", "*", "slot-0"))
	if len(slotMatches) != 1 {
		t.Fatalf("expected 1 slot-0 dir under run_dst DataDir, got %+v", slotMatches)
	}
	if _, err := os.Stat(filepath.Join(slotMatches[0], "dirty_feature.go")); err != nil {
		t.Fatalf("expected dirty_feature.go synced into slot-0: %v", err)
	}
	if _, err := os.Stat(filepath.Join(slotMatches[0], ".env")); !os.IsNotExist(err) {
		t.Fatal("expected .env NOT synced into slot-0")
	}

	// 3. Verify HTTP /api/artifacts/{id} download works and source workspace .env was untouched
	artMarker := "[Remote Artifacts]\n"
	idx := strings.Index(out, artMarker)
	rest := out[idx+len(artMarker):]
	patchIdx := strings.Index(rest, "\n[Remote Patch ")
	var arts []protocol.TeamArtifactRef
	if err := json.Unmarshal([]byte(strings.TrimSpace(rest[:patchIdx])), &arts); err != nil || len(arts) != 1 {
		t.Fatalf("failed to parse returned artifacts JSON: %v (%+v)", err, arts)
	}
	dlReq, _ := http.NewRequest(http.MethodGet, httpSrv.URL+arts[0].DownloadURL, nil)
	dlReq.Header.Set("Authorization", "Bearer tok-phase2-test")
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("artifact HTTP GET failed: %v status=%d", err, dlResp.StatusCode)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if string(dlBytes) != "FAKEPNG" {
		t.Fatalf("unexpected artifact content %q", string(dlBytes))
	}

	// 4. Verify POST /api/v1/runners/run_dst/teamwork-cache/clear cleans slot-0!
	clrReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/v1/runners/run_dst/teamwork-cache/clear", nil)
	clrResp, err := http.DefaultClient.Do(clrReq)
	if err != nil || clrResp.StatusCode != http.StatusOK {
		t.Fatalf("teamwork cache clear endpoint failed: %v status=%d", err, clrResp.StatusCode)
	}
	var clrOut protocol.TeamCacheClearResultPayload
	_ = json.NewDecoder(clrResp.Body).Decode(&clrOut)
	clrResp.Body.Close()
	if !clrOut.OK || clrOut.RemovedSlots != 1 {
		t.Fatalf("expected 1 cleared slot, got %+v", clrOut)
	}
}
