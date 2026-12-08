package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/sreenivas-sadhu-prabhakara/heat-number-material-traceability-ledger/internal/trace"
)

type harness struct {
	t    *testing.T
	srv  *Server
	data string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	data := filepath.Join(t.TempDir(), "ledger-data.json")
	store, err := OpenStore(data)
	if err != nil {
		t.Fatal(err)
	}
	ui := fstest.MapFS{"index.html": {Data: []byte("<title>ledger</title>")}}
	srv := NewServer(store, ui)
	srv.today = func() string { return "2026-05-01" }
	return &harness{t: t, srv: srv, data: data}
}

func (h *harness) do(method, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if method != http.MethodGet {
		req.Header.Set("X-Ledger", "1")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)
	return rec
}

// call sends JSON and decodes the reply into out, failing unless the status
// is the one expected.
func (h *harness) call(method, path string, in any, want int, out any) string {
	h.t.Helper()
	var body []byte
	if in != nil {
		body, _ = json.Marshal(in)
	}
	rec := h.do(method, path, body, nil)
	if rec.Code != want {
		h.t.Fatalf("%s %s: status %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			h.t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body.String())
		}
	}
	return rec.Body.String()
}

var fakePDF = []byte("%PDF-1.4\n% mill test certificate EN 10204 3.1, heat A12345\n%%EOF\n")

// seed walks the whole flow over HTTP: receive, attach, release, job, issue,
// make, ship.
func seed(h *harness) (heatID, jobID, shipID int, sha string) {
	var heat trace.Heat
	h.call("POST", "/api/heats", map[string]any{
		"heatNo": "A12345", "grade": "EN 1.4404 (316L)", "mill": "Mill One", "form": "bar", "size": "Ø30",
		"certNo": "MTC-9", "certType": "EN 10204 3.1", "receivedOn": "2026-04-01", "unit": "kg", "received": "120.5",
	}, 200, &heat)
	if heat.Status != trace.Quarantine || heat.Received.String() != "120.5" || heat.CertType != trace.Cert31 {
		h.t.Fatalf("heat: %+v", heat)
	}
	rec := h.do("POST", "/api/heats/"+strconv.Itoa(heat.ID)+"/cert", fakePDF, map[string]string{"X-Filename": "MTC%209.pdf"})
	if rec.Code != 200 {
		h.t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &heat)
	if heat.Cert == nil || heat.Cert.Name != "MTC 9.pdf" || heat.Cert.ContentType != "application/pdf" {
		h.t.Fatalf("cert: %+v", heat.Cert)
	}
	h.call("POST", "/api/heats/"+strconv.Itoa(heat.ID)+"/status", map[string]any{
		"status": "released", "checks": map[string]bool{"heatMarked": true, "gradeMatchesOrder": true, "resultsReviewed": true},
	}, 200, &heat)
	if heat.StatusOn != "2026-05-01" {
		h.t.Fatalf("status date defaults to today: %+v", heat)
	}

	var job trace.Job
	h.call("POST", "/api/jobs", map[string]any{"jobNo": "J-1", "customer": "Acme Auto", "partNo": "SHAFT", "partRev": "B", "customerPo": "PO-55", "grade": "en 1.4404 (316l)", "minCert": "3.1"}, 200, &job)
	h.call("POST", "/api/movements", map[string]any{"kind": "issue", "on": "2026-04-02", "heatId": heat.ID, "jobId": job.ID, "qty": "40.25"}, 200, nil)
	h.call("POST", "/api/movements", map[string]any{"kind": "made", "on": "2026-04-03", "heatId": heat.ID, "jobId": job.ID, "parts": 200}, 200, nil)
	var ship trace.Shipment
	h.call("POST", "/api/shipments", map[string]any{"shipNo": "DC/2026/17", "jobId": job.ID, "shippedOn": "2026-04-10", "docRef": "INV-9", "autoParts": 150}, 200, &ship)
	return heat.ID, job.ID, ship.ID, heat.Cert.SHA256
}

func TestFullFlowAndState(t *testing.T) {
	h := newHarness(t)
	heatID, _, _, sha := seed(h)
	if want := sha256.Sum256(fakePDF); hex.EncodeToString(want[:]) != sha {
		t.Fatal("the certificate must be stored under its own SHA-256")
	}

	var st stateResponse
	h.call("GET", "/api/state", nil, 200, &st)
	if len(st.Heats) != 1 || st.Heats[0].Balance.OnHand.String() != "80.25" || st.Heats[0].Balance.PartsShipped != 150 {
		t.Fatalf("state heats: %+v", st.Heats)
	}
	if len(st.Jobs) != 1 || st.Jobs[0].Usage[0].Available() != 50 || len(st.Retention) != 1 || st.Retention[0].RetainUntil != "2036-04-10" {
		t.Fatalf("state: %+v", st)
	}
	if len(st.CertTypes) != 4 || st.Today != "2026-05-01" {
		t.Fatalf("state meta: %+v", st)
	}

	var tr trace.HeatTrace
	h.call("GET", "/api/heats/"+strconv.Itoa(heatID)+"/trace", nil, 200, &tr)
	if len(tr.Customers) != 1 || tr.Customers[0] != "Acme Auto" || tr.PartsInShop != 50 {
		t.Fatalf("trace: %+v", tr)
	}

	// the ledger survives a restart
	store, err := OpenStore(h.data)
	if err != nil {
		t.Fatal(err)
	}
	store.Read(func(l *trace.Ledger) {
		if len(l.Shipments) != 1 || l.Balance(heatID).OnHand.String() != "80.25" {
			t.Fatalf("reloaded: %+v", l)
		}
	})
	info, err := os.Stat(h.data)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("data file should be owner-only: %v %v", info.Mode(), err)
	}
}

func TestCertificateOutputs(t *testing.T) {
	h := newHarness(t)
	h.call("PUT", "/api/settings", map[string]any{"company": "Precision Turned <Parts>", "signatory": "R. Rao", "signatoryRole": "QA Manager", "retentionYears": 15}, 200, nil)
	_, _, shipID, sha := seed(h)
	id := strconv.Itoa(shipID)

	var c trace.Certificate
	h.call("GET", "/api/shipments/"+id+"/certificate", nil, 200, &c)
	if !c.Clean || c.TotalParts != 150 || c.RetainUntil != "2041-04-10" {
		t.Fatalf("certificate: %+v", c)
	}

	rec := h.do("GET", "/api/shipments/"+id+"/certificate.html", nil, nil)
	page := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(page, "A12345") || !strings.Contains(page, sha) || !strings.Contains(page, "/api/certs/"+sha) ||
		!strings.Contains(page, "Precision Turned &lt;Parts&gt;") || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("html %d:\n%s", rec.Code, page)
	}

	rec = h.do("GET", "/api/shipments/"+id+"/certificate.csv", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "traceability-DC_2026_17.csv") || !strings.Contains(rec.Body.String(), "A12345") {
		t.Fatalf("csv: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}

	rec = h.do("GET", "/api/certs/"+sha, nil, nil)
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), fakePDF) || rec.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("cert download: %d", rec.Code)
	}
	if rec := h.do("GET", "/api/certs/..%2F..%2Fetc", nil, nil); rec.Code != 400 {
		t.Fatalf("a malformed fingerprint must be refused, got %d", rec.Code)
	}
	if rec := h.do("GET", "/api/certs/"+strings.Repeat("0", 64), nil, nil); rec.Code != 404 {
		t.Fatalf("an unknown fingerprint is not found, got %d", rec.Code)
	}

	rec = h.do("GET", "/api/shipments/"+id+"/pack.zip", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("pack: %d %s", rec.Code, rec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		r, _ := f.Open()
		files[f.Name], _ = io.ReadAll(r)
		r.Close()
	}
	certName := "mill-certificates/A12345-" + sha[:8] + ".pdf"
	if !bytes.Equal(files[certName], fakePDF) || files["traceability-certificate.html"] == nil || files["traceability.csv"] == nil {
		t.Fatalf("pack files: %v", keys(files))
	}
	if !bytes.Contains(files["traceability-certificate.html"], []byte(`href="`+certName+`"`)) {
		t.Fatal("the certificate in the pack must link to the bundled mill certificate")
	}
	// every sum in the manifest matches its file
	sums := 0
	for _, line := range strings.Split(string(files["SHA256SUMS.txt"]), "\n") {
		sum, name, ok := strings.Cut(line, "  ")
		if !ok {
			continue
		}
		sums++
		got := sha256.Sum256(files[name])
		if hex.EncodeToString(got[:]) != sum {
			t.Fatalf("manifest sum wrong for %s", name)
		}
	}
	if sums != 3 {
		t.Fatalf("manifest should list 3 files, lists %d", sums)
	}

	// a certificate altered on disk is caught rather than shipped
	path, _ := h.srv.store.CertPath(sha)
	if err := os.WriteFile(path, []byte("%PDF-1.4 tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := h.do("GET", "/api/shipments/"+id+"/pack.zip", nil, nil); rec.Code != 500 || !strings.Contains(rec.Body.String(), "changed on disk") {
		t.Fatalf("tampered cert: %d %s", rec.Code, rec.Body.String())
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestRefusals(t *testing.T) {
	h := newHarness(t)
	heatID, jobID, shipID, _ := seed(h)

	// cross-site writes lack the header and are refused before any handler runs
	req := httptest.NewRequest("POST", "/api/jobs", strings.NewReader(`{"jobNo":"X","customer":"C","partNo":"P"}`))
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing header: %d", rec.Code)
	}

	// ledger rules come back as 400 with the reason
	body := h.call("POST", "/api/movements", map[string]any{"kind": "issue", "on": "2026-04-02", "heatId": heatID, "jobId": jobID, "qty": "500"}, 400, nil)
	if !strings.Contains(body, "on hand") {
		t.Fatal(body)
	}
	body = h.call("DELETE", "/api/heats/"+strconv.Itoa(heatID), nil, 400, nil)
	if !strings.Contains(body, "cannot be deleted") {
		t.Fatal(body)
	}
	h.call("POST", "/api/jobs", map[string]any{"jobNo": "J-2", "customer": "C", "partNo": "P", "bogus": 1}, 400, nil)
	h.call("PUT", "/api/settings", map[string]any{"retentionYears": 0}, 400, nil)
	h.call("GET", "/api/heats/abc/trace", nil, 400, nil)
	h.call("GET", "/api/heats/999/trace", nil, 404, nil)
	h.call("GET", "/api/shipments/999/certificate", nil, 404, nil)

	// only PDF, PNG and JPEG are accepted as a certificate
	rec = h.do("POST", "/api/heats/"+strconv.Itoa(heatID)+"/cert", []byte("<html><script>alert(1)</script></html>"), nil)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "PDF, PNG or JPEG") {
		t.Fatalf("html upload: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do("POST", "/api/heats/999/cert", fakePDF, nil); rec.Code != 404 {
		t.Fatalf("upload to missing heat: %d", rec.Code)
	}

	// unwinding works in order over HTTP
	h.call("DELETE", "/api/shipments/"+strconv.Itoa(shipID), nil, 200, nil)
	var st stateResponse
	h.call("GET", "/api/state", nil, 200, &st)
	if len(st.Shipments) != 0 {
		t.Fatal("shipment should be gone")
	}
}

func TestOpenStoreRefusesAnUnbalancedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.json")
	bad := `{"heats":[{"id":1,"heatNo":"X","mill":"M","grade":"G","unit":"kg","received":"1","receivedOn":"2026-01-01"}],` +
		`"jobs":[{"id":2,"jobNo":"J","customer":"C","partNo":"P"}],` +
		`"movements":[{"id":3,"kind":"issue","on":"2026-01-02","heatId":1,"jobId":2,"qty":"2"}]}`
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(path); err == nil || !strings.Contains(err.Error(), "does not balance") {
		t.Fatalf("want a balance error, got %v", err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(path); err == nil {
		t.Fatal("bad JSON must be refused")
	}
	s, err := OpenStore(filepath.Join(t.TempDir(), "new.json"))
	if err != nil || !strings.HasSuffix(s.CertDir(), "new-certs") {
		t.Fatalf("fresh store: %v %v", s, err)
	}
}

func TestFileSafe(t *testing.T) {
	for in, want := range map[string]string{"DC/2026/17": "DC_2026_17", "../x": "_x", "": "unnamed", "A-1_b.2": "A-1_b.2"} {
		if got := fileSafe(in); got != want {
			t.Errorf("fileSafe(%q) = %q, want %q", in, got, want)
		}
	}
}
