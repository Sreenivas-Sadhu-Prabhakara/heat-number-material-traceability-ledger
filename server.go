package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/heat-number-material-traceability-ledger/internal/trace"
)

const (
	maxBodyBytes = 1 << 20  // JSON edits are small
	maxCertBytes = 25 << 20 // a scanned multi-page mill certificate
)

// Server wires the local web interface and the JSON API over one Store.
type Server struct {
	store *Store
	ui    fs.FS
	mux   *http.ServeMux
	today func() string
}

// NewServer builds the router.
func NewServer(store *Store, ui fs.FS) *Server {
	s := &Server{store: store, ui: ui, mux: http.NewServeMux(), today: func() string { return time.Now().Format(time.DateOnly) }}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	// Every change must carry a header a plain cross-site form cannot send, so
	// a page open in another tab cannot post into this ledger.
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Ledger") != "1" {
		writeError(w, http.StatusForbidden, errors.New("changes must come from the ledger's own page"))
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.Handle("GET /", http.FileServerFS(s.ui))

	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("PUT /api/settings", s.handleSettings)

	s.mux.HandleFunc("POST /api/heats", s.handlePutHeat)
	s.mux.HandleFunc("DELETE /api/heats/{id}", s.handleDeleteHeat)
	s.mux.HandleFunc("POST /api/heats/{id}/status", s.handleStatus)
	s.mux.HandleFunc("POST /api/heats/{id}/cert", s.handleUploadCert)
	s.mux.HandleFunc("GET /api/heats/{id}/trace", s.handleTrace)
	s.mux.HandleFunc("GET /api/heats.csv", s.handleHeatsCSV)
	s.mux.HandleFunc("GET /api/certs/{sha}", s.handleGetCert)

	s.mux.HandleFunc("POST /api/jobs", s.handlePutJob)
	s.mux.HandleFunc("DELETE /api/jobs/{id}", s.handleDeleteJob)

	s.mux.HandleFunc("POST /api/movements", s.handleRecord)
	s.mux.HandleFunc("DELETE /api/movements/{id}", s.handleDeleteMovement)

	s.mux.HandleFunc("POST /api/shipments", s.handleShip)
	s.mux.HandleFunc("DELETE /api/shipments/{id}", s.handleDeleteShipment)
	s.mux.HandleFunc("GET /api/shipments/{id}/certificate", s.handleCertificateJSON)
	s.mux.HandleFunc("GET /api/shipments/{id}/certificate.html", s.handleCertificateHTML)
	s.mux.HandleFunc("GET /api/shipments/{id}/certificate.csv", s.handleCertificateCSV)
	s.mux.HandleFunc("GET /api/shipments/{id}/pack.zip", s.handlePack)
}

// ---------- state ----------

type heatRow struct {
	trace.Heat
	Balance trace.Balance `json:"balance"`
}

type jobRow struct {
	trace.Job
	Usage []trace.Usage `json:"usage"`
}

type certTypeInfo struct {
	Code  trace.CertType `json:"code"`
	Label string         `json:"label"`
}

type stateResponse struct {
	Today     string           `json:"today"`
	DataFile  string           `json:"dataFile"`
	CertDir   string           `json:"certDir"`
	Settings  trace.Settings   `json:"settings"`
	Heats     []heatRow        `json:"heats"`
	Jobs      []jobRow         `json:"jobs"`
	Movements []trace.Movement `json:"movements"`
	Shipments []trace.Shipment `json:"shipments"`
	Retention []trace.Retained `json:"retention"`
	CertTypes []certTypeInfo   `json:"certTypes"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	out := stateResponse{Today: s.today(), DataFile: s.store.Path(), CertDir: s.store.CertDir(), Heats: []heatRow{}, Jobs: []jobRow{}}
	for _, c := range trace.AllCertTypes() {
		out.CertTypes = append(out.CertTypes, certTypeInfo{Code: c, Label: c.Label()})
	}
	s.store.Read(func(l *trace.Ledger) {
		out.Settings = l.Settings
		for _, h := range l.Heats {
			out.Heats = append(out.Heats, heatRow{Heat: h, Balance: l.Balance(h.ID)})
		}
		for _, j := range l.Jobs {
			out.Jobs = append(out.Jobs, jobRow{Job: j, Usage: l.JobUsage(j.ID)})
		}
		out.Movements = append([]trace.Movement{}, l.Movements...)
		out.Shipments = append([]trace.Shipment{}, l.Shipments...)
		out.Retention = l.Retention()
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var in trace.Settings
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if in.RetentionYears < 1 || in.RetentionYears > 100 {
		writeError(w, http.StatusBadRequest, errors.New("the retention period must be between 1 and 100 years"))
		return
	}
	if err := s.store.Write(func(l *trace.Ledger) error {
		l.Settings = in
		return nil
	}); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

// ---------- heats ----------

func (s *Server) handlePutHeat(w http.ResponseWriter, r *http.Request) {
	var in trace.Heat
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved trace.Heat
	s.write(w, func(l *trace.Ledger) (err error) { saved, err = l.PutHeat(in); return }, func() any { return saved })
}

func (s *Server) handleDeleteHeat(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.write(w, func(l *trace.Ledger) error { return l.DeleteHeat(id) }, func() any { return map[string]int{"deleted": id} })
}

type statusRequest struct {
	Status trace.Status `json:"status"`
	Checks trace.Checks `json:"checks"`
	Note   string       `json:"note"`
	On     string       `json:"on"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in statusRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(in.On) == "" {
		in.On = s.today()
	}
	var saved trace.Heat
	s.write(w, func(l *trace.Ledger) (err error) {
		saved, err = l.SetStatus(id, in.Status, in.Checks, in.Note, in.On)
		return
	}, func() any { return saved })
}

// certTypes are the only files accepted as a certificate: what a mill sends
// and what a phone or scanner produces. The type is decided from the bytes,
// not from what the browser claims.
var certTypes = map[string]string{"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg"}

func (s *Server) handleUploadCert(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCertBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("the certificate is larger than %d MB", maxCertBytes>>20))
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("the file is empty"))
		return
	}
	kind := http.DetectContentType(data)
	if _, ok := certTypes[kind]; !ok {
		writeError(w, http.StatusBadRequest, fmt.Errorf("a certificate must be a PDF, PNG or JPEG; this looks like %s", kind))
		return
	}
	name := strings.TrimSpace(r.Header.Get("X-Filename"))
	if decoded, err := url.PathUnescape(name); err == nil {
		name = decoded
	}
	if name == "" {
		name = "mill-certificate" + certTypes[kind]
	}
	var exists bool
	s.store.Read(func(l *trace.Ledger) { _, exists = l.Heat(id) })
	if !exists {
		writeError(w, http.StatusNotFound, fmt.Errorf("no heat with id %d", id))
		return
	}
	sha, err := s.store.PutCert(data)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	file := trace.CertFile{SHA256: sha, Name: name, ContentType: kind, Size: int64(len(data))}
	var saved trace.Heat
	s.write(w, func(l *trace.Ledger) (err error) { saved, err = l.AttachCert(id, file); return }, func() any { return saved })
}

func (s *Server) handleGetCert(w http.ResponseWriter, r *http.Request) {
	sha := r.PathValue("sha")
	path, err := s.store.CertPath(sha)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var file *trace.CertFile
	s.store.Read(func(l *trace.Ledger) {
		for _, h := range l.Heats {
			if h.Cert != nil && h.Cert.SHA256 == sha {
				file = h.Cert
				return
			}
		}
	})
	if file == nil {
		writeError(w, http.StatusNotFound, errors.New("no heat on the ledger holds that certificate"))
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("the certificate file is missing from %s", s.store.CertDir()))
		return
	}
	w.Header().Set("Content-Type", file.ContentType)
	w.Header().Set("Content-Disposition", "inline; filename="+strconv.Quote(asciiName(file.Name)))
	_, _ = w.Write(data)
}

func (s *Server) handleTrace(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var out trace.HeatTrace
	var err error
	s.store.Read(func(l *trace.Ledger) { out, err = l.ForwardTrace(id) })
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleHeatsCSV(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	s.store.Read(func(l *trace.Ledger) { _ = trace.WriteHeatsCSV(&buf, l) })
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="heat-register.csv"`)
	_, _ = w.Write(buf.Bytes())
}

// ---------- jobs ----------

func (s *Server) handlePutJob(w http.ResponseWriter, r *http.Request) {
	var in trace.Job
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved trace.Job
	s.write(w, func(l *trace.Ledger) (err error) { saved, err = l.PutJob(in); return }, func() any { return saved })
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.write(w, func(l *trace.Ledger) error { return l.DeleteJob(id) }, func() any { return map[string]int{"deleted": id} })
}

// ---------- movements ----------

func (s *Server) handleRecord(w http.ResponseWriter, r *http.Request) {
	var in trace.Movement
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved trace.Movement
	s.write(w, func(l *trace.Ledger) (err error) { saved, err = l.Record(in); return }, func() any { return saved })
}

func (s *Server) handleDeleteMovement(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.write(w, func(l *trace.Ledger) error { return l.DeleteMovement(id) }, func() any { return map[string]int{"deleted": id} })
}

// ---------- shipments ----------

type shipRequest struct {
	trace.Shipment
	AutoParts int `json:"autoParts"`
}

func (s *Server) handleShip(w http.ResponseWriter, r *http.Request) {
	var in shipRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved trace.Shipment
	s.write(w, func(l *trace.Ledger) (err error) { saved, err = l.Ship(in.Shipment, in.AutoParts); return }, func() any { return saved })
}

func (s *Server) handleDeleteShipment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.write(w, func(l *trace.Ledger) error { return l.DeleteShipment(id) }, func() any { return map[string]int{"deleted": id} })
}

func (s *Server) certificate(w http.ResponseWriter, r *http.Request) (trace.Certificate, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return trace.Certificate{}, false
	}
	var c trace.Certificate
	var err error
	s.store.Read(func(l *trace.Ledger) { c, err = l.Certificate(id, s.today()) })
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return c, false
	}
	return c, true
}

func (s *Server) handleCertificateJSON(w http.ResponseWriter, r *http.Request) {
	if c, ok := s.certificate(w, r); ok {
		writeJSON(w, http.StatusOK, c)
	}
}

func (s *Server) handleCertificateHTML(w http.ResponseWriter, r *http.Request) {
	c, ok := s.certificate(w, r)
	if !ok {
		return
	}
	var buf bytes.Buffer
	if err := renderCertificate(&buf, c, func(f trace.CertFile) string { return "/api/certs/" + f.SHA256 }); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", certificateCSP)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleCertificateCSV(w http.ResponseWriter, r *http.Request) {
	c, ok := s.certificate(w, r)
	if !ok {
		return
	}
	var buf bytes.Buffer
	if err := trace.WriteCertificateCSV(&buf, c); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+strconv.Quote("traceability-"+fileSafe(c.Shipment.ShipNo)+".csv"))
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handlePack(w http.ResponseWriter, r *http.Request) {
	c, ok := s.certificate(w, r)
	if !ok {
		return
	}
	var buf bytes.Buffer
	if err := buildPack(&buf, c, s.store.CertPath); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename="+strconv.Quote("trace-pack-"+fileSafe(c.Shipment.ShipNo)+".zip"))
	_, _ = w.Write(buf.Bytes())
}

// ---------- plumbing ----------

// write applies a ledger edit, saves, and answers with the result — or with
// the ledger's own explanation of why the edit was refused.
func (s *Server) write(w http.ResponseWriter, fn func(l *trace.Ledger) error, result func() any) {
	if err := s.store.Write(fn); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, result())
}

func pathID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%q is not an id", r.PathValue("id")))
		return 0, false
	}
	return id, true
}

func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("could not read the request: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
