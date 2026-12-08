package trace

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func q(t *testing.T, s string) Qty {
	t.Helper()
	v, err := ParseQty(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func wantErr(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error containing %q, got none", contains)
	}
	if !strings.Contains(err.Error(), contains) {
		t.Fatalf("expected an error containing %q, got %q", contains, err)
	}
}

// shop builds a small but complete ledger: two heats of 316L bar, both
// released on 3.1 certificates, one job for an auto customer that requires 3.1.
func shop(t *testing.T) (*Ledger, Heat, Heat, Job) {
	t.Helper()
	l := New()
	heat := must[Heat](t)
	h1 := heat(l.PutHeat(Heat{HeatNo: "A12345", Grade: "AISI 316L", Mill: "Mill One", Form: "round bar", Size: "Ø25",
		CertNo: "MTC-1", CertType: "3.1", ReceivedOn: "2026-01-10", Unit: Kg, Received: q(t, "100")}))
	h2 := heat(l.PutHeat(Heat{HeatNo: "B777", Grade: "aisi 316l", Mill: "Mill Two", CertNo: "MTC-2", CertType: "3.1",
		ReceivedOn: "2026-02-01", Unit: Kg, Received: q(t, "50")}))
	h1 = heat(l.AttachCert(h1.ID, CertFile{SHA256: strings.Repeat("a", 64), Name: "mtc1.pdf", ContentType: "application/pdf", Size: 10}))
	h2 = heat(l.AttachCert(h2.ID, CertFile{SHA256: strings.Repeat("b", 64), Name: "mtc2.pdf", ContentType: "application/pdf", Size: 10}))
	all := Checks{HeatMarked: true, GradeMatchesOrder: true, ResultsReviewed: true}
	h1 = heat(l.SetStatus(h1.ID, Released, all, "", "2026-01-11"))
	h2 = heat(l.SetStatus(h2.ID, Released, all, "", "2026-02-02"))
	j := must[Job](t)(l.PutJob(Job{JobNo: "J-100", Customer: "Acme Auto", PartNo: "SHAFT-7", PartRev: "C", Grade: "AISI 316L", MinCert: "3.1"}))
	return l, h1, h2, j
}

func TestParseQty(t *testing.T) {
	good := map[string]Qty{"12": 12000, "12.5": 12500, "0.125": 125, ".5": 500, "1,250.75": 1250750, " 3 ": 3000, "0": 0}
	for in, want := range good {
		got, err := ParseQty(in)
		if err != nil || got != want {
			t.Errorf("ParseQty(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-1", "1.2345", "abc", "1.", "1e3", "12kg", "9999999999999999"} {
		if _, err := ParseQty(in); err == nil {
			t.Errorf("ParseQty(%q) should fail", in)
		}
	}
}

func TestQtyExactArithmeticAndJSON(t *testing.T) {
	var sum Qty
	for range 10 {
		sum += q(t, "0.1")
	}
	if sum != q(t, "1") || sum.String() != "1" {
		t.Fatalf("ten times 0.1 kg is %s, want exactly 1", sum)
	}
	for _, tc := range []struct {
		q    Qty
		want string
	}{{12500, "12.5"}, {125, "0.125"}, {3000, "3"}, {-1500, "-1.5"}, {0, "0"}} {
		if tc.q.String() != tc.want {
			t.Errorf("%d prints %q, want %q", int64(tc.q), tc.q.String(), tc.want)
		}
	}
	raw, _ := json.Marshal(struct{ Q Qty }{12500})
	if string(raw) != `{"Q":"12.5"}` {
		t.Fatalf("marshal: %s", raw)
	}
	var back struct{ Q Qty }
	for _, in := range []string{`{"Q":"12.5"}`, `{"Q":12.5}`} {
		if err := json.Unmarshal([]byte(in), &back); err != nil || back.Q != 12500 {
			t.Fatalf("unmarshal %s: %d %v", in, back.Q, err)
		}
	}
	if err := json.Unmarshal([]byte(`{"Q":"1.23456"}`), &back); err == nil {
		t.Fatal("four decimals should be refused")
	}
}

func TestCertTypes(t *testing.T) {
	for in, want := range map[string]CertType{"3.1": Cert31, "EN 10204 3.2": Cert32, "en10204 2.2": Cert22, "31": Cert31, "3.1 cert": Cert31, "Type 2.1": Cert21, "": CertNone} {
		got, err := ParseCertType(in)
		if err != nil || got != want {
			t.Errorf("ParseCertType(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseCertType("3.3"); err == nil {
		t.Error("3.3 is not an EN 10204 type")
	}
	cases := []struct {
		have, need CertType
		ok         bool
	}{
		{Cert31, Cert31, true}, {Cert32, Cert31, true}, {Cert22, Cert31, false}, {Cert21, Cert22, false},
		{CertNone, Cert21, false}, {CertNone, CertNone, true}, {Cert21, CertNone, true},
	}
	for _, c := range cases {
		if c.have.Meets(c.need) != c.ok {
			t.Errorf("%q meets %q = %v, want %v", c.have, c.need, !c.ok, c.ok)
		}
	}
}

func TestPutHeatValidation(t *testing.T) {
	l := New()
	base := Heat{HeatNo: "H1", Grade: "EN8", Mill: "M", ReceivedOn: "2026-03-01", Unit: Kg, Received: 1000}
	for _, tc := range []struct {
		edit func(*Heat)
		want string
	}{
		{func(h *Heat) { h.HeatNo = " " }, "heat number is required"},
		{func(h *Heat) { h.Mill = "" }, "mill"},
		{func(h *Heat) { h.Grade = "" }, "grade"},
		{func(h *Heat) { h.Unit = "ton" }, "unit"},
		{func(h *Heat) { h.Received = 0 }, "more than nothing"},
		{func(h *Heat) { h.ReceivedOn = "01/03/2026" }, "YYYY-MM-DD"},
		{func(h *Heat) { h.CertType = "4.0" }, "EN 10204"},
	} {
		h := base
		tc.edit(&h)
		_, err := l.PutHeat(h)
		wantErr(t, err, tc.want)
	}
	h := must[Heat](t)(l.PutHeat(base))
	if h.Status != Quarantine || h.ID == 0 {
		t.Fatalf("a new heat starts in quarantine with an id: %+v", h)
	}
	dup := base
	dup.HeatNo = "h1"
	_, err := l.PutHeat(dup)
	wantErr(t, err, "already on the ledger")
	// same heat number from another mill is a different heat
	other := base
	other.Mill = "Other Mill"
	must[Heat](t)(l.PutHeat(other))
	// same heat, another lot, is a different heat
	lot := base
	lot.LotNo = "2"
	must[Heat](t)(l.PutHeat(lot))
}

func TestReleaseNeedsCertAndChecks(t *testing.T) {
	l := New()
	h := must[Heat](t)(l.PutHeat(Heat{HeatNo: "H1", Grade: "EN8", Mill: "M", ReceivedOn: "2026-03-01", Unit: Kg, Received: 1000}))
	all := Checks{true, true, true}
	_, err := l.SetStatus(h.ID, Released, all, "", "2026-03-02")
	wantErr(t, err, "certificate number")
	h.CertNo, h.CertType, h.CertRef = "C1", Cert31, "QA cabinet, file 4"
	must[Heat](t)(l.PutHeat(h))
	_, err = l.SetStatus(h.ID, Released, Checks{HeatMarked: true, GradeMatchesOrder: true}, "", "2026-03-02")
	wantErr(t, err, "chemistry and mechanical")
	h = must[Heat](t)(l.SetStatus(h.ID, Released, all, "", "2026-03-02"))
	if h.Status != Released {
		t.Fatal("should be released")
	}
	_, err = l.SetStatus(h.ID, Hold, all, " ", "2026-03-03")
	wantErr(t, err, "say why")
	_, err = l.SetStatus(h.ID, "approved", all, "", "2026-03-03")
	wantErr(t, err, "not a status")

	// changing the certificate of a released heat sends it back for review
	h.CertType = Cert22
	h = must[Heat](t)(l.PutHeat(h))
	if h.Status != Quarantine || h.Checks.all() {
		t.Fatalf("cert change should re-quarantine: %+v", h)
	}
}

func TestIssueRules(t *testing.T) {
	l, h1, _, j := shop(t)
	mv := must[Movement](t)
	_, err := l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "100.001")})
	wantErr(t, err, "on hand")
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "40")}))

	// a 2.2 heat cannot go to a job that requires 3.1
	weak := must[Heat](t)(l.PutHeat(Heat{HeatNo: "W1", Grade: "AISI 316L", Mill: "M3", CertNo: "X", CertType: "2.2", CertRef: "paper", ReceivedOn: "2026-03-01", Unit: Kg, Received: 1000}))
	must[Heat](t)(l.SetStatus(weak.ID, Released, Checks{true, true, true}, "", "2026-03-01"))
	_, err = l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: weak.ID, JobID: j.ID, Qty: 1})
	wantErr(t, err, "at least an EN 10204 3.1")

	// wrong grade
	steel := must[Heat](t)(l.PutHeat(Heat{HeatNo: "S1", Grade: "AISI 304", Mill: "M3", CertNo: "Y", CertType: "3.1", CertRef: "paper", ReceivedOn: "2026-03-01", Unit: Kg, Received: 1000}))
	must[Heat](t)(l.SetStatus(steel.ID, Released, Checks{true, true, true}, "", "2026-03-01"))
	_, err = l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: steel.ID, JobID: j.ID, Qty: 1})
	wantErr(t, err, "calls for AISI 316L")

	// quarantined material never reaches the floor
	raw := must[Heat](t)(l.PutHeat(Heat{HeatNo: "Q1", Grade: "AISI 316L", Mill: "M3", ReceivedOn: "2026-03-01", Unit: Kg, Received: 1000}))
	_, err = l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: raw.ID, JobID: j.ID, Qty: 1})
	wantErr(t, err, "not released")

	// closed job
	j.Closed = true
	must[Job](t)(l.PutJob(j))
	_, err = l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: 1})
	wantErr(t, err, "closed")
}

func TestMovementShapes(t *testing.T) {
	l, h1, h2, j := shop(t)
	for _, tc := range []struct {
		m    Movement
		want string
	}{
		{Movement{Kind: Issue, On: "", HeatID: h1.ID, JobID: j.ID, Qty: 1}, "date is required"},
		{Movement{Kind: Issue, On: "2026-03-01", HeatID: 999, JobID: j.ID, Qty: 1}, "choose the heat"},
		{Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: 999, Qty: 1}, "choose the job"},
		{Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID}, "more than nothing"},
		{Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: 1, Parts: 2}, "own 'made' entry"},
		{Movement{Kind: Made, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID}, "at least one"},
		{Movement{Kind: Made, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Parts: 1, Qty: 1}, "counts parts"},
		{Movement{Kind: Made, On: "2026-03-01", HeatID: h2.ID, JobID: j.ID, Parts: 1}, "never drawn material"},
		{Movement{Kind: Return, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: 1}, "holds 0"},
		{Movement{Kind: "move", On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: 1}, "not an entry kind"},
		{Movement{Kind: Scrap, On: "2026-03-01", HeatID: h1.ID, Qty: q(t, "200")}, "on hand"},
	} {
		_, err := l.Record(tc.m)
		wantErr(t, err, tc.want)
	}
	// scrap with no job is fine
	must[Movement](t)(l.Record(Movement{Kind: Scrap, On: "2026-03-01", HeatID: h1.ID, Qty: q(t, "0.5"), Note: "rusted end"}))
	if got := l.Balance(h1.ID).OnHand; got != q(t, "99.5") {
		t.Fatalf("on hand after scrap = %s", got)
	}
}

func TestMassBalanceAndUsage(t *testing.T) {
	l, h1, _, j := shop(t)
	mv := must[Movement](t)
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "30.25")}))
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-02", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "10")}))
	mv(l.Record(Movement{Kind: Return, On: "2026-03-05", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "2.125")}))
	mv(l.Record(Movement{Kind: Scrap, On: "2026-03-05", HeatID: h1.ID, Qty: q(t, "1")}))
	mv(l.Record(Movement{Kind: Made, On: "2026-03-06", HeatID: h1.ID, JobID: j.ID, Parts: 120}))

	b := l.Balance(h1.ID)
	if b.Issued != q(t, "40.25") || b.Returned != q(t, "2.125") || b.Scrapped != q(t, "1") || b.OnHand != q(t, "60.875") || b.PartsMade != 120 {
		t.Fatalf("balance: %+v", b)
	}
	u := l.Usage(j.ID, h1.ID)
	if u.NetIssued != q(t, "38.125") || u.Made != 120 || u.Available() != 120 {
		t.Fatalf("usage: %+v", u)
	}
	_, err := l.Record(Movement{Kind: Return, On: "2026-03-07", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "38.126")})
	wantErr(t, err, "cannot return")
}

func TestShipAllocatesOldestHeatFirstAndRefusesOvership(t *testing.T) {
	l, h1, h2, j := shop(t)
	mv := must[Movement](t)
	// h2 used first on the floor, but h1 was received first
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h2.ID, JobID: j.ID, Qty: q(t, "10")}))
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "10")}))
	mv(l.Record(Movement{Kind: Made, On: "2026-03-02", HeatID: h2.ID, JobID: j.ID, Parts: 50}))
	mv(l.Record(Movement{Kind: Made, On: "2026-03-02", HeatID: h1.ID, JobID: j.ID, Parts: 30}))

	s := must[Shipment](t)(l.Ship(Shipment{ShipNo: "DC-1", JobID: j.ID, ShippedOn: "2026-03-10"}, 40))
	if len(s.Lines) != 2 || s.Lines[0].HeatID != h1.ID || s.Lines[0].Parts != 30 || s.Lines[1].HeatID != h2.ID || s.Lines[1].Parts != 10 {
		t.Fatalf("allocation: %+v", s.Lines)
	}
	_, err := l.Ship(Shipment{ShipNo: "DC-2", JobID: j.ID, ShippedOn: "2026-03-11"}, 41)
	wantErr(t, err, "40 unshipped parts")
	_, err = l.Ship(Shipment{ShipNo: "dc-1", JobID: j.ID, ShippedOn: "2026-03-11"}, 1)
	wantErr(t, err, "already on the ledger")
	_, err = l.Ship(Shipment{ShipNo: "DC-2", JobID: j.ID, ShippedOn: "2026-03-11", Lines: []ShipLine{{HeatID: h1.ID, Parts: 1}}}, 0)
	wantErr(t, err, "0 unshipped parts made from heat A12345")

	// explicit lines merge duplicates
	s2 := must[Shipment](t)(l.Ship(Shipment{ShipNo: "DC-2", JobID: j.ID, ShippedOn: "2026-03-11",
		Lines: []ShipLine{{HeatID: h2.ID, Parts: 5}, {HeatID: h2.ID, Parts: 5}, {HeatID: h1.ID, Parts: 0}}}, 0))
	if len(s2.Lines) != 1 || s2.Parts() != 10 {
		t.Fatalf("merged lines: %+v", s2.Lines)
	}
	_, err = l.Ship(Shipment{ShipNo: "DC-3", JobID: j.ID, ShippedOn: "2026-03-11"}, 0)
	wantErr(t, err, "how many parts")
}

func TestDeletesCannotOrphanShippedParts(t *testing.T) {
	l, h1, h2, j := shop(t)
	issue := must[Movement](t)(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "10")}))
	made := must[Movement](t)(l.Record(Movement{Kind: Made, On: "2026-03-02", HeatID: h1.ID, JobID: j.ID, Parts: 10}))
	s := must[Shipment](t)(l.Ship(Shipment{ShipNo: "DC-1", JobID: j.ID, ShippedOn: "2026-03-10"}, 10))

	wantErr(t, l.DeleteMovement(made.ID), "only 0 are recorded as made")
	wantErr(t, l.DeleteMovement(issue.ID), "without ever drawing")
	wantErr(t, l.DeleteHeat(h1.ID), "cannot be deleted")
	wantErr(t, l.DeleteJob(j.ID), "cannot be deleted")
	if len(l.Movements) != 2 || len(l.Shipments) != 1 {
		t.Fatal("a refused delete must leave the ledger untouched")
	}

	// unwinding in order works
	if err := l.DeleteShipment(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteMovement(made.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteMovement(issue.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteHeat(h2.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestIdentityLockedOnceUsed(t *testing.T) {
	l, h1, _, j := shop(t)
	must[Movement](t)(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "1")}))
	edited := h1
	edited.HeatNo = "A12346"
	_, err := l.PutHeat(edited)
	wantErr(t, err, "locked")
	// a harmless edit (where the bar is racked) is allowed and keeps the release
	edited = h1
	edited.Notes = "rack 4"
	h := must[Heat](t)(l.PutHeat(edited))
	if h.Status != Released || h.Cert == nil {
		t.Fatalf("an edit must not drop status or cert: %+v", h)
	}
	// cannot cut the received quantity below what has been used
	edited.Received = q(t, "0.5")
	_, err = l.PutHeat(edited)
	wantErr(t, err, "overdrawn")
}

func TestForwardTraceForARecall(t *testing.T) {
	l, h1, h2, j := shop(t)
	j2 := must[Job](t)(l.PutJob(Job{JobNo: "J-200", Customer: "Bolt Aero", PartNo: "PIN-3", MinCert: "3.1"}))
	mv := must[Movement](t)
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "20")}))
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j2.ID, Qty: q(t, "5")}))
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h2.ID, JobID: j.ID, Qty: q(t, "5")}))
	mv(l.Record(Movement{Kind: Made, On: "2026-03-02", HeatID: h1.ID, JobID: j.ID, Parts: 100}))
	mv(l.Record(Movement{Kind: Made, On: "2026-03-02", HeatID: h1.ID, JobID: j2.ID, Parts: 40}))
	mv(l.Record(Movement{Kind: Made, On: "2026-03-02", HeatID: h2.ID, JobID: j.ID, Parts: 25}))
	must[Shipment](t)(l.Ship(Shipment{ShipNo: "DC-9", JobID: j.ID, ShippedOn: "2026-03-20"}, 110))
	must[Shipment](t)(l.Ship(Shipment{ShipNo: "DC-5", JobID: j2.ID, ShippedOn: "2026-03-15"}, 40))

	// the mill writes: heat A12345 is suspect
	must[Heat](t)(l.SetStatus(h1.ID, Hold, Checks{}, "mill notice: low Mo", "2026-04-01"))
	tr := must[HeatTrace](t)(l.ForwardTrace(h1.ID))
	if len(tr.Jobs) != 2 || len(tr.Shipments) != 2 || tr.Balance.PartsMade != 140 || tr.Balance.PartsShipped != 140 || tr.PartsInShop != 0 {
		t.Fatalf("trace: %+v", tr)
	}
	if tr.Shipments[0].ShipNo != "DC-5" || tr.Shipments[1].Parts != 100 {
		t.Fatalf("shipments in date order with heat-only parts: %+v", tr.Shipments)
	}
	if strings.Join(tr.Customers, ",") != "Acme Auto,Bolt Aero" {
		t.Fatalf("customers: %v", tr.Customers)
	}
	// h2 only reached Acme, 10 of its 25 parts
	tr2 := must[HeatTrace](t)(l.ForwardTrace(h2.ID))
	if len(tr2.Customers) != 1 || tr2.PartsInShop != 15 || tr2.Shipments[0].Parts != 10 {
		t.Fatalf("trace h2: %+v", tr2)
	}
	// the held heat can no longer be issued
	_, err := l.Record(Movement{Kind: Issue, On: "2026-04-02", HeatID: h1.ID, JobID: j.ID, Qty: 1})
	wantErr(t, err, "hold")
	if got := l.FindHeats("a123"); len(got) != 1 || got[0].ID != h1.ID {
		t.Fatalf("find: %+v", got)
	}
	_, err = l.ForwardTrace(999)
	wantErr(t, err, "no heat")
}

func TestCertificate(t *testing.T) {
	l, h1, h2, j := shop(t)
	mv := must[Movement](t)
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "20")}))
	mv(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h2.ID, JobID: j.ID, Qty: q(t, "5")}))
	mv(l.Record(Movement{Kind: Made, On: "2026-03-02", HeatID: h1.ID, JobID: j.ID, Parts: 60}))
	mv(l.Record(Movement{Kind: Made, On: "2026-03-02", HeatID: h2.ID, JobID: j.ID, Parts: 20}))
	s := must[Shipment](t)(l.Ship(Shipment{ShipNo: "DC-1", JobID: j.ID, ShippedOn: "2024-02-29", DocRef: "INV-77"}, 70))

	c := must[Certificate](t)(l.Certificate(s.ID, "2026-03-10"))
	if !c.Clean || c.TotalParts != 70 || len(c.Lines) != 2 || c.Lines[0].Heat.CertNo != "MTC-1" || c.Lines[1].Parts != 10 {
		t.Fatalf("certificate: %+v", c)
	}
	if c.RetainUntil != "2034-02-28" {
		t.Fatalf("retain until %s; 29 Feb + 10 years should land on 28 Feb", c.RetainUntil)
	}

	// later the heat goes on hold: the certificate still prints, flagged
	must[Heat](t)(l.SetStatus(h2.ID, Hold, Checks{}, "customer complaint", "2026-03-11"))
	c = must[Certificate](t)(l.Certificate(s.ID, "2026-03-12"))
	if c.Clean || len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "B777") {
		t.Fatalf("held heat should be flagged: %+v", c.Warnings)
	}

	var buf bytes.Buffer
	if err := WriteCertificateCSV(&buf, c); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Count(out, "\n") != 3 || !strings.Contains(out, "DC-1,2024-02-29,INV-77,Acme Auto") || !strings.Contains(out, strings.Repeat("a", 64)) {
		t.Fatalf("csv:\n%s", out)
	}
	_, err := l.Certificate(999, "2026-03-12")
	wantErr(t, err, "no shipment")
}

func TestPaperOnlyCertIsFlagged(t *testing.T) {
	l := New()
	h := must[Heat](t)(l.PutHeat(Heat{HeatNo: "P1", Grade: "EN8", Mill: "M", CertNo: "C", CertType: "2.2", CertRef: "blue file", ReceivedOn: "2026-01-01", Unit: Pieces, Received: q(t, "10")}))
	must[Heat](t)(l.SetStatus(h.ID, Released, Checks{true, true, true}, "", "2026-01-01"))
	j := must[Job](t)(l.PutJob(Job{JobNo: "J1", Customer: "C", PartNo: "P"}))
	must[Movement](t)(l.Record(Movement{Kind: Issue, On: "2026-01-02", HeatID: h.ID, JobID: j.ID, Qty: q(t, "10")}))
	must[Movement](t)(l.Record(Movement{Kind: Made, On: "2026-01-02", HeatID: h.ID, JobID: j.ID, Parts: 10}))
	s := must[Shipment](t)(l.Ship(Shipment{ShipNo: "S1", JobID: j.ID, ShippedOn: "2026-01-03"}, 10))
	c := must[Certificate](t)(l.Certificate(s.ID, "2026-01-03"))
	if c.Clean || !strings.Contains(c.Warnings[0], "paper only (blue file)") {
		t.Fatalf("paper cert: %+v", c.Warnings)
	}
}

func TestRetention(t *testing.T) {
	l, h1, h2, j := shop(t)
	l.Settings.RetentionYears = 5
	must[Movement](t)(l.Record(Movement{Kind: Issue, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Qty: q(t, "1")}))
	must[Movement](t)(l.Record(Movement{Kind: Made, On: "2026-03-01", HeatID: h1.ID, JobID: j.ID, Parts: 4}))
	must[Shipment](t)(l.Ship(Shipment{ShipNo: "A", JobID: j.ID, ShippedOn: "2026-04-01"}, 2))
	must[Shipment](t)(l.Ship(Shipment{ShipNo: "B", JobID: j.ID, ShippedOn: "2026-06-30"}, 2))
	r := l.Retention()
	if len(r) != 2 || r[0].Heat.ID != h2.ID || r[0].RetainUntil != "2031-02-01" || r[1].LastShipped != "2026-06-30" || r[1].Shipments != 2 || r[1].RetainUntil != "2031-06-30" {
		t.Fatalf("retention: %+v", r)
	}
}

func TestNormaliseAndCheckOnLoadedFile(t *testing.T) {
	var l Ledger
	if err := json.Unmarshal([]byte(`{"heats":[{"id":7,"heatNo":"X","mill":"M","grade":"G","unit":"kg","received":"5","receivedOn":"2026-01-01","status":"quarantine"}]}`), &l); err != nil {
		t.Fatal(err)
	}
	l.Normalise()
	if l.NextID != 8 || l.Settings.RetentionYears != DefaultRetentionYears || l.Jobs == nil || l.Shipments == nil {
		t.Fatalf("normalise: %+v", l)
	}
	if err := l.Check(); err != nil {
		t.Fatal(err)
	}
	l.Movements = append(l.Movements, Movement{ID: 7, Kind: Scrap, HeatID: 7, Qty: 1})
	wantErr(t, l.Check(), "id 7 is used by both")
	l.Movements[0].ID = 9
	l.Movements[0].Qty = q(t, "6")
	wantErr(t, l.Check(), "overdrawn")
}

func TestHeatsCSVEscapesFormulas(t *testing.T) {
	l := New()
	must[Heat](t)(l.PutHeat(Heat{HeatNo: "=HYPERLINK(\"x\")", Grade: "G", Mill: "M", ReceivedOn: "2026-01-01", Unit: Metre, Received: q(t, "6.5")}))
	var buf bytes.Buffer
	if err := WriteHeatsCSV(&buf, l); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"'=HYPERLINK(""x"")"`) || !strings.Contains(buf.String(), ",m,6.5,0,0,0,6.5,0,0,quarantine,") {
		t.Fatalf("csv:\n%s", buf.String())
	}
}
