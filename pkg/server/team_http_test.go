package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestTeamHTTPBundlesArtifactsAndSecurityHeaders(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.UpsertRunner(ctx, store.RunnerRecord{
		ID:        "run_test",
		Name:      "Test",
		AuthToken: "runner-tok-123",
	})

	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.teamStore.bundleMaxBytes = 1024

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Upload bundle with runner AuthToken -> GET returns exact bytes + nosniff
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/internal/teamwork/bundles?name=repo.bundle", bytes.NewReader([]byte("BUNDLE_BYTES")))
	req.Header.Set("Authorization", "Bearer runner-tok-123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("bundle upload failed: status=%v err=%v", resp.StatusCode, err)
	}
	var bOut struct {
		BundleID  string `json:"bundle_id"`
		SHA256    string `json:"sha256"`
		SizeBytes int64  `json:"size_bytes"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&bOut)
	resp.Body.Close()
	if bOut.BundleID == "" || bOut.SizeBytes != 12 {
		t.Fatalf("unexpected bundle upload response: %+v", bOut)
	}

	dlReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/internal/teamwork/bundles/"+bOut.BundleID, nil)
	dlReq.Header.Set("Authorization", "Bearer runner-tok-123")
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("bundle download failed: err=%v status=%d", err, dlResp.StatusCode)
	}
	if dlResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff")
	}
	dlResp.Body.Close()

	// 2. Oversized bundle rejected with 413
	bigReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/internal/teamwork/bundles", bytes.NewReader(make([]byte, 4096)))
	bigReq.Header.Set("Authorization", "Bearer runner-tok-123")
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil || bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized bundle, got %d (err=%v)", bigResp.StatusCode, err)
	}
	bigResp.Body.Close()

	// 3. Upload HTML artifact vs PNG screenshot -> security headers MUST prevent inline SVG/HTML XSS
	htmlReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/internal/teamwork/artifacts?name=evil.html&kind=report&mime=text/html", strings.NewReader("<script>alert(1)</script>"))
	htmlReq.Header.Set("Authorization", "Bearer runner-tok-123")
	htmlResp, err := http.DefaultClient.Do(htmlReq)
	if err != nil || htmlResp.StatusCode != http.StatusOK {
		t.Fatalf("html artifact upload failed: %v", err)
	}
	var htmlRef protocol.TeamArtifactRef
	_ = json.NewDecoder(htmlResp.Body).Decode(&htmlRef)
	htmlResp.Body.Close()

	getHTML, _ := http.NewRequest(http.MethodGet, ts.URL+htmlRef.DownloadURL, nil)
	getHTML.Header.Set("Authorization", "Bearer runner-tok-123")
	getHTMLResp, err := http.DefaultClient.Do(getHTML)
	if err != nil || getHTMLResp.StatusCode != http.StatusOK {
		t.Fatalf("get html artifact failed: %v", err)
	}
	if getHTMLResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff header")
	}
	if disp := getHTMLResp.Header.Get("Content-Disposition"); !strings.HasPrefix(disp, "attachment;") {
		t.Fatalf("expected HTML artifact forced to attachment, got %q", disp)
	}
	getHTMLResp.Body.Close()

	pngReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/internal/teamwork/artifacts?name=smoke.png&kind=screenshot&mime=image/png", bytes.NewReader([]byte("PNGDATA")))
	pngReq.Header.Set("Authorization", "Bearer runner-tok-123")
	pngResp, err := http.DefaultClient.Do(pngReq)
	if err != nil || pngResp.StatusCode != http.StatusOK {
		t.Fatalf("png artifact upload failed: %v", err)
	}
	var pngRef protocol.TeamArtifactRef
	_ = json.NewDecoder(pngResp.Body).Decode(&pngRef)
	pngResp.Body.Close()

	getPNG, _ := http.NewRequest(http.MethodGet, ts.URL+pngRef.DownloadURL, nil)
	getPNG.Header.Set("Authorization", "Bearer runner-tok-123")
	getPNGResp, _ := http.DefaultClient.Do(getPNG)
	if disp := getPNGResp.Header.Get("Content-Disposition"); !strings.HasPrefix(disp, "inline;") {
		t.Fatalf("expected safe PNG screenshot inline disposition, got %q", disp)
	}
	getPNGResp.Body.Close()

	pdfReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/internal/teamwork/artifacts?name=report.pdf&kind=report&mime=application/pdf", bytes.NewReader([]byte("%PDF-1.4\n")))
	pdfReq.Header.Set("Authorization", "Bearer runner-tok-123")
	pdfResp, err := http.DefaultClient.Do(pdfReq)
	if err != nil || pdfResp.StatusCode != http.StatusOK {
		t.Fatalf("pdf artifact upload failed: %v", err)
	}
	var pdfRef protocol.TeamArtifactRef
	_ = json.NewDecoder(pdfResp.Body).Decode(&pdfRef)
	pdfResp.Body.Close()

	getPDF, _ := http.NewRequest(http.MethodGet, ts.URL+pdfRef.DownloadURL, nil)
	getPDF.Header.Set("Authorization", "Bearer runner-tok-123")
	getPDFResp, _ := http.DefaultClient.Do(getPDF)
	if disp := getPDFResp.Header.Get("Content-Disposition"); !strings.HasPrefix(disp, "inline;") {
		t.Fatalf("expected PDF inline disposition, got %q", disp)
	}
	if csp := getPDFResp.Header.Get("Content-Security-Policy"); csp != "sandbox" {
		t.Fatalf("expected sandbox CSP for PDF, got %q", csp)
	}
	getPDFResp.Body.Close()

	// 4. Sweep expired items
	removed := srv.teamStore.sweepExpired(time.Now().Add(80 * time.Hour))
	if removed < 4 {
		t.Fatalf("expected all 4 expired items swept, got %d", removed)
	}
}
