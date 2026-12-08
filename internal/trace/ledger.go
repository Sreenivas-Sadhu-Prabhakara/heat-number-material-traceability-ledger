// Package trace is the traceability ledger itself: heats of raw material
// received against a mill certificate, the material issued from them to jobs,
// the parts made from each heat on each job, and the shipments those parts
// left in. It has no I/O; the caller loads and saves it.
//
// The ledger keeps one promise: every part that leaves the shop in a shipment
// can be traced back to the heat it was made from and the certificate that
// came with that heat, and every heat can be traced forward to every job and
// every customer it reached. Each edit is applied to a copy, the whole ledger
// is re-checked, and the copy replaces the original only if the check passes,
// so no edit — including a deletion — can leave a shipped part without a heat.
package trace

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Status is where a heat stands in incoming inspection.
type Status string

const (
	Quarantine Status = "quarantine" // received, certificate not yet reviewed
	Released   Status = "released"   // certificate reviewed, may be issued to jobs
	Hold       Status = "hold"       // suspect: may not be issued; trace it forward
	Rejected   Status = "rejected"   // failed review; may not be issued
)

// Unit is what a heat is counted in.
type Unit string

const (
	Kg     Unit = "kg"
	Metre  Unit = "m"
	Pieces Unit = "pcs"
)

func validUnit(u Unit) bool { return u == Kg || u == Metre || u == Pieces }

// MoveKind is the kind of entry in the material ledger.
type MoveKind string

const (
	Issue  MoveKind = "issue"  // material from a heat to a job
	Return MoveKind = "return" // unused material from a job back to its heat
	Scrap  MoveKind = "scrap"  // material written off a heat
	Made   MoveKind = "made"   // finished parts made on a job from a heat
)

// CertFile is a mill certificate kept beside the data file, named by its
// SHA-256 so the copy retained years later can be shown to be the copy that
// was received.
type CertFile struct {
	SHA256      string `json:"sha256"`
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
}

// Checks are the incoming-inspection questions a heat must pass before it is
// released to the floor.
type Checks struct {
	HeatMarked        bool `json:"heatMarked"`        // the heat number on the material matches the certificate
	GradeMatchesOrder bool `json:"gradeMatchesOrder"` // the grade and specification on the certificate match the purchase order
	ResultsReviewed   bool `json:"resultsReviewed"`   // chemistry and mechanical results reviewed against the specification
}

func (c Checks) all() bool { return c.HeatMarked && c.GradeMatchesOrder && c.ResultsReviewed }

// Heat is one heat (or lot) of raw material as received.
type Heat struct {
	ID         int       `json:"id"`
	HeatNo     string    `json:"heatNo"`
	LotNo      string    `json:"lotNo"`
	Grade      string    `json:"grade"` // material and specification, e.g. "AISI 316L / ASTM A276"
	Form       string    `json:"form"`  // bar, plate, tube, forging...
	Size       string    `json:"size"`
	Mill       string    `json:"mill"` // the manufacturer that melted it
	Supplier   string    `json:"supplier"`
	PONo       string    `json:"poNo"`
	CertNo     string    `json:"certNo"`
	CertType   CertType  `json:"certType"`
	CertDate   string    `json:"certDate"`
	CertRef    string    `json:"certRef"` // where the paper original is kept
	Cert       *CertFile `json:"cert"`
	ReceivedOn string    `json:"receivedOn"`
	Unit       Unit      `json:"unit"`
	Received   Qty       `json:"received"`
	Checks     Checks    `json:"checks"`
	Status     Status    `json:"status"`
	StatusNote string    `json:"statusNote"`
	StatusOn   string    `json:"statusOn"`
	Notes      string    `json:"notes"`
}

// Label names a heat the way the floor does: heat number, lot, mill.
func (h Heat) Label() string {
	s := h.HeatNo
	if h.LotNo != "" {
		s += " / lot " + h.LotNo
	}
	return s + " (" + h.Mill + ")"
}

// Job is a work order: one part number for one customer.
type Job struct {
	ID         int      `json:"id"`
	JobNo      string   `json:"jobNo"`
	Customer   string   `json:"customer"`
	PartNo     string   `json:"partNo"`
	PartRev    string   `json:"partRev"`
	CustomerPO string   `json:"customerPo"`
	Grade      string   `json:"grade"`   // required material; blank means any
	MinCert    CertType `json:"minCert"` // weakest certificate the customer accepts
	Closed     bool     `json:"closed"`
	Notes      string   `json:"notes"`
}

// Movement is one entry in the material ledger.
type Movement struct {
	ID     int      `json:"id"`
	Kind   MoveKind `json:"kind"`
	On     string   `json:"on"`
	HeatID int      `json:"heatId"`
	JobID  int      `json:"jobId"`
	Qty    Qty      `json:"qty"`
	Parts  int      `json:"parts"`
	Note   string   `json:"note"`
}

// ShipLine is how many parts in a shipment were made from one heat.
type ShipLine struct {
	HeatID int `json:"heatId"`
	Parts  int `json:"parts"`
}

// Shipment is parts from one job leaving the shop.
type Shipment struct {
	ID        int        `json:"id"`
	ShipNo    string     `json:"shipNo"`
	JobID     int        `json:"jobId"`
	ShippedOn string     `json:"shippedOn"`
	DocRef    string     `json:"docRef"` // invoice, delivery challan or packing list number
	Lines     []ShipLine `json:"lines"`
	Note      string     `json:"note"`
}

// Parts is the total number of parts in the shipment.
func (s Shipment) Parts() int {
	n := 0
	for _, l := range s.Lines {
		n += l.Parts
	}
	return n
}

// Settings are the shop's own details for the certificate it issues.
type Settings struct {
	Company        string `json:"company"`
	Address        string `json:"address"`
	Signatory      string `json:"signatory"`
	SignatoryRole  string `json:"signatoryRole"`
	RetentionYears int    `json:"retentionYears"`
}

// DefaultRetentionYears is how long a mill certificate is kept after the last
// shipment it went into. It is this tool's default, not a rule: customers and
// sectors set their own record-retention periods (check your customer's
// requirements and contract) and the figure is editable.
const DefaultRetentionYears = 10

// Ledger is the whole register.
type Ledger struct {
	Settings  Settings   `json:"settings"`
	Heats     []Heat     `json:"heats"`
	Jobs      []Job      `json:"jobs"`
	Movements []Movement `json:"movements"`
	Shipments []Shipment `json:"shipments"`
	NextID    int        `json:"nextId"`
}

// New returns an empty ledger with default settings.
func New() *Ledger {
	l := &Ledger{}
	l.Normalise()
	return l
}

// Normalise fills defaults after loading a file.
func (l *Ledger) Normalise() {
	if l.Heats == nil {
		l.Heats = []Heat{}
	}
	if l.Jobs == nil {
		l.Jobs = []Job{}
	}
	if l.Movements == nil {
		l.Movements = []Movement{}
	}
	if l.Shipments == nil {
		l.Shipments = []Shipment{}
	}
	if l.Settings.RetentionYears <= 0 {
		l.Settings.RetentionYears = DefaultRetentionYears
	}
	high := 0
	for _, h := range l.Heats {
		high = max(high, h.ID)
	}
	for _, j := range l.Jobs {
		high = max(high, j.ID)
	}
	for _, m := range l.Movements {
		high = max(high, m.ID)
	}
	for _, s := range l.Shipments {
		high = max(high, s.ID)
	}
	if l.NextID <= high {
		l.NextID = high + 1
	}
}

func (l *Ledger) clone() *Ledger {
	c := *l
	c.Heats = slices.Clone(l.Heats)
	c.Jobs = slices.Clone(l.Jobs)
	c.Movements = slices.Clone(l.Movements)
	c.Shipments = slices.Clone(l.Shipments)
	for i := range c.Shipments {
		c.Shipments[i].Lines = slices.Clone(c.Shipments[i].Lines)
	}
	return &c
}

// commit runs fn on a copy, checks the copy, and adopts it only if both pass.
func (l *Ledger) commit(fn func(c *Ledger) error) error {
	c := l.clone()
	if err := fn(c); err != nil {
		return err
	}
	if err := c.Check(); err != nil {
		return err
	}
	*l = *c
	return nil
}

func (l *Ledger) newID() int {
	id := l.NextID
	l.NextID++
	return id
}

// ---------- lookups ----------

// Heat finds a heat by id.
func (l *Ledger) Heat(id int) (Heat, bool) {
	for _, h := range l.Heats {
		if h.ID == id {
			return h, true
		}
	}
	return Heat{}, false
}

// Job finds a job by id.
func (l *Ledger) Job(id int) (Job, bool) {
	for _, j := range l.Jobs {
		if j.ID == id {
			return j, true
		}
	}
	return Job{}, false
}

// Shipment finds a shipment by id.
func (l *Ledger) Shipment(id int) (Shipment, bool) {
	for _, s := range l.Shipments {
		if s.ID == id {
			return s, true
		}
	}
	return Shipment{}, false
}

func (l *Ledger) heatIndex(id int) int {
	return slices.IndexFunc(l.Heats, func(h Heat) bool { return h.ID == id })
}

func (l *Ledger) jobIndex(id int) int {
	return slices.IndexFunc(l.Jobs, func(j Job) bool { return j.ID == id })
}

// ---------- validation helpers ----------

func parseDate(field, raw string, required bool) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		if required {
			return "", fmt.Errorf("%s is required", field)
		}
		return "", nil
	}
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return "", fmt.Errorf("%s %q is not a date in the form YYYY-MM-DD", field, raw)
	}
	return s, nil
}

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

// normGrade compares grades ignoring case and spacing, so "SS 316L" and
// "ss316l" are the same material but "316" and "316L" are not.
func normGrade(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(s), ""))
}

func trimHeat(h *Heat) {
	for _, p := range []*string{&h.HeatNo, &h.LotNo, &h.Grade, &h.Form, &h.Size, &h.Mill, &h.Supplier, &h.PONo, &h.CertNo, &h.CertRef, &h.Notes} {
		*p = strings.TrimSpace(*p)
	}
}

// ---------- heats ----------

// PutHeat adds a heat (ID 0) or edits one. A new heat always starts in
// quarantine. Once material from a heat has moved, the fields that identify
// it — heat number, lot, mill, grade and unit — are locked, because changing
// them would silently re-label parts already made. Changing the certificate
// number or type of a released heat sends it back to quarantine for review.
func (l *Ledger) PutHeat(in Heat) (Heat, error) {
	trimHeat(&in)
	if in.HeatNo == "" {
		return Heat{}, errors.New("the heat number is required — it is the whole point of the ledger")
	}
	if in.Mill == "" {
		return Heat{}, errors.New("the mill (manufacturer) is required: heat numbers are only unique within one mill")
	}
	if in.Grade == "" {
		return Heat{}, errors.New("the material grade is required")
	}
	if !validUnit(in.Unit) {
		return Heat{}, fmt.Errorf("unit %q is not kg, m or pcs", in.Unit)
	}
	if in.Received <= 0 {
		return Heat{}, errors.New("the quantity received must be more than nothing")
	}
	var err error
	if in.ReceivedOn, err = parseDate("the received date", in.ReceivedOn, true); err != nil {
		return Heat{}, err
	}
	if in.CertDate, err = parseDate("the certificate date", in.CertDate, false); err != nil {
		return Heat{}, err
	}
	if _, err := ParseCertType(string(in.CertType)); err != nil {
		return Heat{}, err
	}
	in.CertType, _ = ParseCertType(string(in.CertType))

	for _, other := range l.Heats {
		if other.ID != in.ID && same(other.Mill, in.Mill) && same(other.HeatNo, in.HeatNo) && same(other.LotNo, in.LotNo) {
			return Heat{}, fmt.Errorf("heat %s is already on the ledger", other.Label())
		}
	}

	var saved Heat
	err = l.commit(func(c *Ledger) error {
		if in.ID == 0 {
			in.ID = c.newID()
			in.Status, in.StatusNote, in.StatusOn = Quarantine, "", ""
			in.Checks, in.Cert = Checks{}, nil
			c.Heats = append(c.Heats, in)
			saved = in
			return nil
		}
		i := c.heatIndex(in.ID)
		if i < 0 {
			return fmt.Errorf("no heat with id %d", in.ID)
		}
		old := c.Heats[i]
		if c.heatMoved(in.ID) {
			if !same(old.HeatNo, in.HeatNo) || !same(old.LotNo, in.LotNo) || !same(old.Mill, in.Mill) || normGrade(old.Grade) != normGrade(in.Grade) || old.Unit != in.Unit {
				return fmt.Errorf("heat %s has already been issued: its heat number, lot, mill, grade and unit are locked", old.Label())
			}
		}
		// status, checks and the attached file are changed by their own actions
		in.Status, in.StatusNote, in.StatusOn = old.Status, old.StatusNote, old.StatusOn
		in.Checks, in.Cert = old.Checks, old.Cert
		if old.Status == Released && (!same(old.CertNo, in.CertNo) || old.CertType != in.CertType) {
			in.Status, in.StatusNote = Quarantine, "certificate details changed after release — review again"
			in.Checks = Checks{}
		}
		c.Heats[i] = in
		saved = in
		return nil
	})
	return saved, err
}

func (l *Ledger) heatMoved(id int) bool {
	return slices.ContainsFunc(l.Movements, func(m Movement) bool { return m.HeatID == id })
}

// SetStatus moves a heat through incoming inspection. Release needs a
// certificate number, an EN 10204 type, the certificate itself (attached or a
// note of where the paper is) and all three checks ticked. Hold and reject
// need a reason.
func (l *Ledger) SetStatus(id int, status Status, checks Checks, note, on string) (Heat, error) {
	note = strings.TrimSpace(note)
	on, err := parseDate("the date", on, true)
	if err != nil {
		return Heat{}, err
	}
	var saved Heat
	err = l.commit(func(c *Ledger) error {
		i := c.heatIndex(id)
		if i < 0 {
			return fmt.Errorf("no heat with id %d", id)
		}
		h := &c.Heats[i]
		switch status {
		case Released:
			var missing []string
			if h.CertNo == "" {
				missing = append(missing, "the certificate number")
			}
			if h.CertType == CertNone {
				missing = append(missing, "the EN 10204 certificate type")
			}
			if h.Cert == nil && h.CertRef == "" {
				missing = append(missing, "the certificate itself (attach it, or say where the paper is kept)")
			}
			if !checks.HeatMarked {
				missing = append(missing, "confirmation that the heat number on the material matches the certificate")
			}
			if !checks.GradeMatchesOrder {
				missing = append(missing, "confirmation that the grade matches the purchase order")
			}
			if !checks.ResultsReviewed {
				missing = append(missing, "review of the chemistry and mechanical results")
			}
			if len(missing) > 0 {
				return fmt.Errorf("heat %s cannot be released without %s", h.Label(), strings.Join(missing, "; "))
			}
		case Hold, Rejected:
			if note == "" {
				return fmt.Errorf("say why heat %s is on %s", h.Label(), status)
			}
		case Quarantine:
		default:
			return fmt.Errorf("%q is not a status: use quarantine, released, hold or rejected", status)
		}
		h.Status, h.Checks, h.StatusNote, h.StatusOn = status, checks, note, on
		saved = *h
		return nil
	})
	return saved, err
}

// AttachCert records the mill certificate file kept for a heat.
func (l *Ledger) AttachCert(id int, f CertFile) (Heat, error) {
	var saved Heat
	err := l.commit(func(c *Ledger) error {
		i := c.heatIndex(id)
		if i < 0 {
			return fmt.Errorf("no heat with id %d", id)
		}
		c.Heats[i].Cert = &f
		saved = c.Heats[i]
		return nil
	})
	return saved, err
}

// DeleteHeat removes a heat that has never moved. One that has is evidence
// and stays; put it on hold or reject it instead.
func (l *Ledger) DeleteHeat(id int) error {
	return l.commit(func(c *Ledger) error {
		i := c.heatIndex(id)
		if i < 0 {
			return fmt.Errorf("no heat with id %d", id)
		}
		if c.heatMoved(id) {
			return fmt.Errorf("heat %s has ledger entries and cannot be deleted; reject it or put it on hold instead", c.Heats[i].Label())
		}
		c.Heats = slices.Delete(c.Heats, i, i+1)
		return nil
	})
}

// ---------- jobs ----------

// PutJob adds a job (ID 0) or edits one.
func (l *Ledger) PutJob(in Job) (Job, error) {
	for _, p := range []*string{&in.JobNo, &in.Customer, &in.PartNo, &in.PartRev, &in.CustomerPO, &in.Grade, &in.Notes} {
		*p = strings.TrimSpace(*p)
	}
	if in.JobNo == "" || in.Customer == "" || in.PartNo == "" {
		return Job{}, errors.New("a job needs a job number, a customer and a part number")
	}
	min, err := ParseCertType(string(in.MinCert))
	if err != nil {
		return Job{}, err
	}
	in.MinCert = min
	for _, other := range l.Jobs {
		if other.ID != in.ID && same(other.JobNo, in.JobNo) {
			return Job{}, fmt.Errorf("job %s is already on the ledger", other.JobNo)
		}
	}
	var saved Job
	err = l.commit(func(c *Ledger) error {
		if in.ID == 0 {
			in.ID = c.newID()
			c.Jobs = append(c.Jobs, in)
		} else {
			i := c.jobIndex(in.ID)
			if i < 0 {
				return fmt.Errorf("no job with id %d", in.ID)
			}
			c.Jobs[i] = in
		}
		saved = in
		return nil
	})
	return saved, err
}

// DeleteJob removes a job with no ledger entries and no shipments.
func (l *Ledger) DeleteJob(id int) error {
	return l.commit(func(c *Ledger) error {
		i := c.jobIndex(id)
		if i < 0 {
			return fmt.Errorf("no job with id %d", id)
		}
		used := slices.ContainsFunc(c.Movements, func(m Movement) bool { return m.JobID == id }) ||
			slices.ContainsFunc(c.Shipments, func(s Shipment) bool { return s.JobID == id })
		if used {
			return fmt.Errorf("job %s has material or shipments against it and cannot be deleted; close it instead", c.Jobs[i].JobNo)
		}
		c.Jobs = slices.Delete(c.Jobs, i, i+1)
		return nil
	})
}

// ---------- movements ----------

// Eligible says why a heat may not be issued to a job, or nil if it may.
func Eligible(h Heat, j Job) error {
	if h.Status != Released {
		return fmt.Errorf("heat %s is %s, not released — only released material goes to the floor", h.Label(), h.Status)
	}
	if j.Grade != "" && normGrade(j.Grade) != normGrade(h.Grade) {
		return fmt.Errorf("job %s calls for %s but heat %s is %s", j.JobNo, j.Grade, h.Label(), h.Grade)
	}
	if !h.CertType.Meets(j.MinCert) {
		got := string(h.CertType)
		if got == "" {
			got = "none"
		}
		return fmt.Errorf("job %s needs at least an EN 10204 %s certificate; heat %s has %s", j.JobNo, j.MinCert, h.Label(), got)
	}
	return nil
}

// Record adds an entry to the material ledger.
//
//   - issue: Qty of a released heat to an open job that accepts its grade and
//     certificate, no more than is on hand.
//   - return: Qty back from a job to the heat it was issued from, no more than
//     the job holds from that heat.
//   - scrap: Qty written off a heat's stock (JobID optional).
//   - made: Parts finished on a job from a heat the job has drawn material from.
func (l *Ledger) Record(in Movement) (Movement, error) {
	in.Note = strings.TrimSpace(in.Note)
	var err error
	if in.On, err = parseDate("the date", in.On, true); err != nil {
		return Movement{}, err
	}
	h, ok := l.Heat(in.HeatID)
	if !ok {
		return Movement{}, errors.New("choose the heat")
	}
	var j Job
	if in.JobID != 0 || in.Kind != Scrap {
		if j, ok = l.Job(in.JobID); !ok {
			return Movement{}, errors.New("choose the job")
		}
	}
	switch in.Kind {
	case Issue, Return, Scrap:
		if in.Qty <= 0 {
			return Movement{}, fmt.Errorf("the quantity to %s must be more than nothing", in.Kind)
		}
		if in.Parts != 0 {
			return Movement{}, errors.New("record finished parts as their own 'made' entry")
		}
	case Made:
		if in.Parts <= 0 {
			return Movement{}, errors.New("the number of parts made must be at least one")
		}
		if in.Qty != 0 {
			return Movement{}, errors.New("a 'made' entry counts parts, not material")
		}
	default:
		return Movement{}, fmt.Errorf("%q is not an entry kind: use issue, return, scrap or made", in.Kind)
	}

	bal := l.Balance(h.ID)
	use := l.Usage(j.ID, h.ID)
	switch in.Kind {
	case Issue:
		if j.Closed {
			return Movement{}, fmt.Errorf("job %s is closed", j.JobNo)
		}
		if err := Eligible(h, j); err != nil {
			return Movement{}, err
		}
		if in.Qty > bal.OnHand {
			return Movement{}, fmt.Errorf("heat %s has %s %s on hand; cannot issue %s", h.Label(), bal.OnHand, h.Unit, in.Qty)
		}
	case Return:
		if in.Qty > use.NetIssued {
			return Movement{}, fmt.Errorf("job %s holds %s %s of heat %s; cannot return %s", j.JobNo, use.NetIssued, h.Unit, h.Label(), in.Qty)
		}
	case Scrap:
		if in.Qty > bal.OnHand {
			return Movement{}, fmt.Errorf("heat %s has %s %s on hand; cannot scrap %s", h.Label(), bal.OnHand, h.Unit, in.Qty)
		}
	case Made:
		if use.Issued == 0 {
			return Movement{}, fmt.Errorf("job %s has never drawn material from heat %s, so no part on it can be made from that heat", j.JobNo, h.Label())
		}
	}

	var saved Movement
	err = l.commit(func(c *Ledger) error {
		in.ID = c.newID()
		c.Movements = append(c.Movements, in)
		saved = in
		return nil
	})
	return saved, err
}

// DeleteMovement removes an entry, if the ledger still balances without it —
// so an issue cannot be deleted while parts made from it are still counted,
// and a 'made' entry cannot be deleted once those parts have shipped.
func (l *Ledger) DeleteMovement(id int) error {
	return l.commit(func(c *Ledger) error {
		i := slices.IndexFunc(c.Movements, func(m Movement) bool { return m.ID == id })
		if i < 0 {
			return fmt.Errorf("no ledger entry with id %d", id)
		}
		c.Movements = slices.Delete(c.Movements, i, i+1)
		return nil
	})
}

// ---------- shipments ----------

// Ship records a shipment. Give Lines to say which heats the parts came from,
// or leave Lines empty and give autoParts to take them from the job's heats
// oldest receipt first. Either way no heat can ship more parts on a job than
// were made from it on that job.
func (l *Ledger) Ship(in Shipment, autoParts int) (Shipment, error) {
	in.ShipNo, in.DocRef, in.Note = strings.TrimSpace(in.ShipNo), strings.TrimSpace(in.DocRef), strings.TrimSpace(in.Note)
	if in.ShipNo == "" {
		return Shipment{}, errors.New("the shipment needs a number")
	}
	var err error
	if in.ShippedOn, err = parseDate("the ship date", in.ShippedOn, true); err != nil {
		return Shipment{}, err
	}
	j, ok := l.Job(in.JobID)
	if !ok {
		return Shipment{}, errors.New("choose the job the parts were made on")
	}
	for _, other := range l.Shipments {
		if same(other.ShipNo, in.ShipNo) {
			return Shipment{}, fmt.Errorf("shipment %s is already on the ledger", other.ShipNo)
		}
	}

	if len(in.Lines) == 0 {
		if autoParts <= 0 {
			return Shipment{}, errors.New("say how many parts are shipping")
		}
		lines, err := l.Allocate(j.ID, autoParts)
		if err != nil {
			return Shipment{}, err
		}
		in.Lines = lines
	} else {
		merged := map[int]int{}
		var order []int
		for _, line := range in.Lines {
			if line.Parts < 0 {
				return Shipment{}, errors.New("a line cannot ship a negative number of parts")
			}
			if line.Parts == 0 {
				continue
			}
			if _, seen := merged[line.HeatID]; !seen {
				order = append(order, line.HeatID)
			}
			merged[line.HeatID] += line.Parts
		}
		in.Lines = nil
		for _, id := range order {
			h, ok := l.Heat(id)
			if !ok {
				return Shipment{}, fmt.Errorf("no heat with id %d", id)
			}
			if avail := l.Usage(j.ID, id).Available(); merged[id] > avail {
				return Shipment{}, fmt.Errorf("job %s has %d unshipped parts made from heat %s; cannot ship %d", j.JobNo, avail, h.Label(), merged[id])
			}
			in.Lines = append(in.Lines, ShipLine{HeatID: id, Parts: merged[id]})
		}
		if len(in.Lines) == 0 {
			return Shipment{}, errors.New("the shipment has no parts in it")
		}
	}

	var saved Shipment
	err = l.commit(func(c *Ledger) error {
		in.ID = c.newID()
		c.Shipments = append(c.Shipments, in)
		saved = in
		return nil
	})
	return saved, err
}

// Allocate picks parts for a shipment from a job's heats, oldest receipt
// first, so the oldest material leaves first.
func (l *Ledger) Allocate(jobID, parts int) ([]ShipLine, error) {
	j, ok := l.Job(jobID)
	if !ok {
		return nil, fmt.Errorf("no job with id %d", jobID)
	}
	rows := l.JobUsage(jobID)
	slices.SortStableFunc(rows, func(a, b Usage) int {
		ha, _ := l.Heat(a.HeatID)
		hb, _ := l.Heat(b.HeatID)
		if c := strings.Compare(ha.ReceivedOn, hb.ReceivedOn); c != 0 {
			return c
		}
		return a.HeatID - b.HeatID
	})
	var lines []ShipLine
	left := parts
	for _, r := range rows {
		if left == 0 {
			break
		}
		take := min(left, r.Available())
		if take > 0 {
			lines = append(lines, ShipLine{HeatID: r.HeatID, Parts: take})
			left -= take
		}
	}
	if left > 0 {
		return nil, fmt.Errorf("job %s has %d unshipped parts on the ledger; cannot ship %d", j.JobNo, parts-left, parts)
	}
	return lines, nil
}

// DeleteShipment removes a shipment record, freeing its parts.
func (l *Ledger) DeleteShipment(id int) error {
	return l.commit(func(c *Ledger) error {
		i := slices.IndexFunc(c.Shipments, func(s Shipment) bool { return s.ID == id })
		if i < 0 {
			return fmt.Errorf("no shipment with id %d", id)
		}
		c.Shipments = slices.Delete(c.Shipments, i, i+1)
		return nil
	})
}

// ---------- balances ----------

// Balance is the mass balance of one heat.
type Balance struct {
	HeatID       int `json:"heatId"`
	Received     Qty `json:"received"`
	Issued       Qty `json:"issued"`
	Returned     Qty `json:"returned"`
	Scrapped     Qty `json:"scrapped"`
	OnHand       Qty `json:"onHand"`
	PartsMade    int `json:"partsMade"`
	PartsShipped int `json:"partsShipped"`
}

// Balance works out what has happened to one heat: received, less issued,
// plus returned, less scrapped, is what should be on the rack.
func (l *Ledger) Balance(heatID int) Balance {
	b := Balance{HeatID: heatID}
	if h, ok := l.Heat(heatID); ok {
		b.Received = h.Received
	}
	for _, m := range l.Movements {
		if m.HeatID != heatID {
			continue
		}
		switch m.Kind {
		case Issue:
			b.Issued += m.Qty
		case Return:
			b.Returned += m.Qty
		case Scrap:
			b.Scrapped += m.Qty
		case Made:
			b.PartsMade += m.Parts
		}
	}
	for _, s := range l.Shipments {
		for _, line := range s.Lines {
			if line.HeatID == heatID {
				b.PartsShipped += line.Parts
			}
		}
	}
	b.OnHand = b.Received - b.Issued + b.Returned - b.Scrapped
	return b
}

// Usage is what one job has done with one heat.
type Usage struct {
	JobID     int `json:"jobId"`
	HeatID    int `json:"heatId"`
	Issued    Qty `json:"issued"`
	Returned  Qty `json:"returned"`
	NetIssued Qty `json:"netIssued"`
	Scrapped  Qty `json:"scrapped"` // scrap booked against this job from this heat (comes off the heat's stock)
	Made      int `json:"made"`
	Shipped   int `json:"shipped"`
}

// Available is how many parts made from the heat on the job have not shipped.
func (u Usage) Available() int { return u.Made - u.Shipped }

// Usage works out one job's use of one heat.
func (l *Ledger) Usage(jobID, heatID int) Usage {
	u := Usage{JobID: jobID, HeatID: heatID}
	for _, m := range l.Movements {
		if m.JobID != jobID || m.HeatID != heatID {
			continue
		}
		switch m.Kind {
		case Issue:
			u.Issued += m.Qty
		case Return:
			u.Returned += m.Qty
		case Scrap:
			u.Scrapped += m.Qty
		case Made:
			u.Made += m.Parts
		}
	}
	for _, s := range l.Shipments {
		if s.JobID != jobID {
			continue
		}
		for _, line := range s.Lines {
			if line.HeatID == heatID {
				u.Shipped += line.Parts
			}
		}
	}
	u.NetIssued = u.Issued - u.Returned
	return u
}

// JobUsage lists every heat a job has touched, in the order first used.
func (l *Ledger) JobUsage(jobID int) []Usage {
	var ids []int
	for _, m := range l.Movements {
		if m.JobID == jobID && !slices.Contains(ids, m.HeatID) {
			ids = append(ids, m.HeatID)
		}
	}
	out := make([]Usage, 0, len(ids))
	for _, id := range ids {
		out = append(out, l.Usage(jobID, id))
	}
	return out
}

// Check re-verifies the whole ledger: every reference resolves, every
// quantity is in the right shape, no heat is overdrawn, no job returns more of
// a heat than it drew, no part is made from a heat its job never drew, and no
// shipment carries more parts from a heat than were made from it on that job.
// Status rules (only released material is issued) are checked at the moment
// of issue, not here: a heat put on hold after it was used does not unmake the
// parts, it makes them suspect, and the forward trace finds them.
func (l *Ledger) Check() error {
	ids := map[int]string{}
	claim := func(id int, what string) error {
		if id <= 0 {
			return fmt.Errorf("%s has no id", what)
		}
		if prev, dup := ids[id]; dup {
			return fmt.Errorf("id %d is used by both %s and %s", id, prev, what)
		}
		ids[id] = what
		return nil
	}
	for _, h := range l.Heats {
		if err := claim(h.ID, "heat "+h.HeatNo); err != nil {
			return err
		}
		if h.Received <= 0 || !validUnit(h.Unit) {
			return fmt.Errorf("heat %s has no valid received quantity", h.Label())
		}
	}
	for _, j := range l.Jobs {
		if err := claim(j.ID, "job "+j.JobNo); err != nil {
			return err
		}
	}
	for _, m := range l.Movements {
		if err := claim(m.ID, "ledger entry"); err != nil {
			return err
		}
		if _, ok := l.Heat(m.HeatID); !ok {
			return fmt.Errorf("ledger entry %d names a heat that is not on the ledger", m.ID)
		}
		if _, ok := l.Job(m.JobID); !ok && (m.Kind != Scrap || m.JobID != 0) {
			return fmt.Errorf("ledger entry %d names a job that is not on the ledger", m.ID)
		}
		if m.Qty < 0 || m.Parts < 0 {
			return fmt.Errorf("ledger entry %d is negative", m.ID)
		}
	}
	for _, s := range l.Shipments {
		if err := claim(s.ID, "shipment "+s.ShipNo); err != nil {
			return err
		}
		if _, ok := l.Job(s.JobID); !ok {
			return fmt.Errorf("shipment %s names a job that is not on the ledger", s.ShipNo)
		}
		for _, line := range s.Lines {
			if _, ok := l.Heat(line.HeatID); !ok || line.Parts <= 0 {
				return fmt.Errorf("shipment %s has a line with no heat or no parts", s.ShipNo)
			}
		}
	}
	for _, h := range l.Heats {
		if b := l.Balance(h.ID); b.OnHand < 0 {
			return fmt.Errorf("heat %s would be overdrawn: %s %s more out than came in", h.Label(), -b.OnHand, h.Unit)
		}
	}
	for _, j := range l.Jobs {
		for _, u := range l.JobUsage(j.ID) {
			h, _ := l.Heat(u.HeatID)
			if u.NetIssued < 0 {
				return fmt.Errorf("job %s would have returned more of heat %s than it drew", j.JobNo, h.Label())
			}
			if u.Made > 0 && u.Issued == 0 {
				return fmt.Errorf("job %s would count parts made from heat %s without ever drawing it", j.JobNo, h.Label())
			}
			if u.Shipped > u.Made {
				return fmt.Errorf("job %s would have shipped %d parts from heat %s but only %d are recorded as made", j.JobNo, u.Shipped, h.Label(), u.Made)
			}
		}
		// a shipped heat the job never touched has no usage row; catch it here
		for _, s := range l.Shipments {
			if s.JobID != j.ID {
				continue
			}
			for _, line := range s.Lines {
				if u := l.Usage(j.ID, line.HeatID); u.Made == 0 {
					h, _ := l.Heat(line.HeatID)
					return fmt.Errorf("shipment %s carries parts from heat %s that job %s never made", s.ShipNo, h.Label(), j.JobNo)
				}
			}
		}
	}
	return nil
}
