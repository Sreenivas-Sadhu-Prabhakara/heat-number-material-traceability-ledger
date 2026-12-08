package trace

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// ---------- forward: heat → jobs → shipments → customers ----------

// JobReach is what one job did with a heat under trace.
type JobReach struct {
	Job   Job   `json:"job"`
	Usage Usage `json:"usage"`
}

// ShipReach is one shipment that carried parts from a heat under trace.
type ShipReach struct {
	ShipmentID int    `json:"shipmentId"`
	ShipNo     string `json:"shipNo"`
	ShippedOn  string `json:"shippedOn"`
	DocRef     string `json:"docRef"`
	Customer   string `json:"customer"`
	JobNo      string `json:"jobNo"`
	PartNo     string `json:"partNo"`
	Parts      int    `json:"parts"`
}

// HeatTrace is the answer to "where did this heat go?" — the question a recall
// or a failed-part investigation starts with.
type HeatTrace struct {
	Heat        Heat        `json:"heat"`
	Balance     Balance     `json:"balance"`
	Jobs        []JobReach  `json:"jobs"`
	Shipments   []ShipReach `json:"shipments"`
	Customers   []string    `json:"customers"`
	PartsInShop int         `json:"partsInShop"` // made from the heat, not yet shipped
	Summary     string      `json:"summary"`
}

// ForwardTrace follows a heat to every job, shipment and customer it reached.
func (l *Ledger) ForwardTrace(heatID int) (HeatTrace, error) {
	h, ok := l.Heat(heatID)
	if !ok {
		return HeatTrace{}, fmt.Errorf("no heat with id %d", heatID)
	}
	t := HeatTrace{Heat: h, Balance: l.Balance(heatID), Jobs: []JobReach{}, Shipments: []ShipReach{}, Customers: []string{}}
	for _, j := range l.Jobs {
		u := l.Usage(j.ID, heatID)
		if u.Issued == 0 && u.Made == 0 && u.Shipped == 0 {
			continue
		}
		t.Jobs = append(t.Jobs, JobReach{Job: j, Usage: u})
		t.PartsInShop += u.Available()
	}
	for _, s := range l.Shipments {
		parts := 0
		for _, line := range s.Lines {
			if line.HeatID == heatID {
				parts += line.Parts
			}
		}
		if parts == 0 {
			continue
		}
		j, _ := l.Job(s.JobID)
		t.Shipments = append(t.Shipments, ShipReach{
			ShipmentID: s.ID, ShipNo: s.ShipNo, ShippedOn: s.ShippedOn, DocRef: s.DocRef,
			Customer: j.Customer, JobNo: j.JobNo, PartNo: j.PartNo, Parts: parts,
		})
		if !slices.ContainsFunc(t.Customers, func(c string) bool { return same(c, j.Customer) }) {
			t.Customers = append(t.Customers, j.Customer)
		}
	}
	slices.SortStableFunc(t.Shipments, func(a, b ShipReach) int { return strings.Compare(a.ShippedOn, b.ShippedOn) })
	slices.Sort(t.Customers)

	t.Summary = fmt.Sprintf("Heat %s: %d parts made on %d job(s); %d shipped in %d shipment(s) to %d customer(s); %d still in the shop; %s %s of material on hand.",
		h.Label(), t.Balance.PartsMade, len(t.Jobs), t.Balance.PartsShipped, len(t.Shipments), len(t.Customers), t.PartsInShop, t.Balance.OnHand, h.Unit)
	return t, nil
}

// FindHeats returns the heats whose heat or lot number contains the text,
// ignoring case — what someone holding a failed part with a stamp on it types.
func (l *Ledger) FindHeats(text string) []Heat {
	q := strings.ToUpper(strings.TrimSpace(text))
	out := []Heat{}
	for _, h := range l.Heats {
		if q == "" || strings.Contains(strings.ToUpper(h.HeatNo), q) || strings.Contains(strings.ToUpper(h.LotNo), q) {
			out = append(out, h)
		}
	}
	return out
}

// ---------- backward: shipment → heats → mill certificates ----------

// CertLine is one heat's contribution to a shipment, as it appears on the
// traceability certificate.
type CertLine struct {
	Parts  int      `json:"parts"`
	Heat   Heat     `json:"heat"`
	Issues []string `json:"issues"`
}

// Certificate is the per-shipment traceability certificate: which parts, for
// whom, made from which heats, under which mill certificates.
type Certificate struct {
	Settings    Settings   `json:"settings"`
	Shipment    Shipment   `json:"shipment"`
	Job         Job        `json:"job"`
	Lines       []CertLine `json:"lines"`
	TotalParts  int        `json:"totalParts"`
	RetainUntil string     `json:"retainUntil"`
	Issued      string     `json:"issued"`
	Clean       bool       `json:"clean"`
	Warnings    []string   `json:"warnings"`
}

// Certificate builds the traceability certificate for a shipment. It does not
// refuse to print one with problems — a shipment that has left has left — but
// it lists every problem on the certificate itself, so it cannot be signed
// without someone seeing them.
func (l *Ledger) Certificate(shipmentID int, issuedOn string) (Certificate, error) {
	s, ok := l.Shipment(shipmentID)
	if !ok {
		return Certificate{}, fmt.Errorf("no shipment with id %d", shipmentID)
	}
	j, _ := l.Job(s.JobID)
	c := Certificate{Settings: l.Settings, Shipment: s, Job: j, Lines: []CertLine{}, Issued: issuedOn, Warnings: []string{}}
	for _, line := range s.Lines {
		h, _ := l.Heat(line.HeatID)
		cl := CertLine{Parts: line.Parts, Heat: h, Issues: []string{}}
		if err := Eligible(h, j); err != nil {
			cl.Issues = append(cl.Issues, err.Error())
		}
		if h.Cert == nil {
			if h.CertRef != "" {
				cl.Issues = append(cl.Issues, "mill certificate is on paper only ("+h.CertRef+"); copy it into the pack by hand")
			} else {
				cl.Issues = append(cl.Issues, "no mill certificate on file")
			}
		}
		c.Lines = append(c.Lines, cl)
		c.TotalParts += line.Parts
		for _, issue := range cl.Issues {
			c.Warnings = append(c.Warnings, "Heat "+h.HeatNo+": "+issue)
		}
	}
	c.RetainUntil = addYears(s.ShippedOn, l.Settings.RetentionYears)
	c.Clean = len(c.Warnings) == 0
	return c, nil
}

// ---------- retention ----------

// Retained is one mill certificate and how long it has to be kept.
type Retained struct {
	Heat        Heat   `json:"heat"`
	LastShipped string `json:"lastShipped"`
	Shipments   int    `json:"shipments"`
	RetainUntil string `json:"retainUntil"`
}

// Retention lists every heat's certificate with the date it can be let go:
// the retention period after the last shipment that carried the heat, or
// after receipt if it never shipped. Most urgent to keep (latest date) last.
func (l *Ledger) Retention() []Retained {
	out := make([]Retained, 0, len(l.Heats))
	for _, h := range l.Heats {
		r := Retained{Heat: h}
		for _, s := range l.Shipments {
			if slices.ContainsFunc(s.Lines, func(line ShipLine) bool { return line.HeatID == h.ID }) {
				r.Shipments++
				if s.ShippedOn > r.LastShipped {
					r.LastShipped = s.ShippedOn
				}
			}
		}
		from := r.LastShipped
		if from == "" {
			from = h.ReceivedOn
		}
		r.RetainUntil = addYears(from, l.Settings.RetentionYears)
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(a, b Retained) int { return strings.Compare(a.RetainUntil, b.RetainUntil) })
	return out
}

// addYears moves a YYYY-MM-DD date on by whole years; 29 February lands on
// 28 February in a common year rather than spilling into March.
func addYears(date string, years int) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return ""
	}
	y := t.Year() + years
	d := t.Day()
	if last := time.Date(y, t.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day(); d > last {
		d = last
	}
	return time.Date(y, t.Month(), d, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}
