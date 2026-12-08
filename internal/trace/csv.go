package trace

import (
	"encoding/csv"
	"io"
	"strconv"
	"strings"
)

// safe stops a spreadsheet treating a cell as a formula: a heat number typed
// as "=1+1" or "@SUM(...)" is shown as text, not run.
func safe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func writeRows(w io.Writer, rows [][]string) error {
	out := csv.NewWriter(w)
	for _, row := range rows {
		for i := range row {
			row[i] = safe(row[i])
		}
		if err := out.Write(row); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

// WriteCertificateCSV writes a shipment's traceability as one row per heat,
// for a customer portal or a spreadsheet.
func WriteCertificateCSV(w io.Writer, c Certificate) error {
	rows := [][]string{{
		"shipment", "shipped_on", "doc_ref", "customer", "customer_po", "job", "part_no", "part_rev",
		"parts", "heat_no", "lot_no", "grade", "form", "size", "mill", "supplier", "cert_no", "en10204_type", "cert_date", "cert_sha256", "issues",
	}}
	for _, line := range c.Lines {
		h := line.Heat
		sha := ""
		if h.Cert != nil {
			sha = h.Cert.SHA256
		}
		rows = append(rows, []string{
			c.Shipment.ShipNo, c.Shipment.ShippedOn, c.Shipment.DocRef, c.Job.Customer, c.Job.CustomerPO, c.Job.JobNo, c.Job.PartNo, c.Job.PartRev,
			strconv.Itoa(line.Parts), h.HeatNo, h.LotNo, h.Grade, h.Form, h.Size, h.Mill, h.Supplier, h.CertNo, string(h.CertType), h.CertDate, sha,
			strings.Join(line.Issues, "; "),
		})
	}
	return writeRows(w, rows)
}

// WriteHeatsCSV writes the heat register with each heat's mass balance.
func WriteHeatsCSV(w io.Writer, l *Ledger) error {
	rows := [][]string{{
		"heat_no", "lot_no", "grade", "form", "size", "mill", "supplier", "po_no", "cert_no", "en10204_type", "cert_date",
		"received_on", "unit", "received", "issued", "returned", "scrapped", "on_hand", "parts_made", "parts_shipped", "status", "status_note",
	}}
	for _, h := range l.Heats {
		b := l.Balance(h.ID)
		rows = append(rows, []string{
			h.HeatNo, h.LotNo, h.Grade, h.Form, h.Size, h.Mill, h.Supplier, h.PONo, h.CertNo, string(h.CertType), h.CertDate,
			h.ReceivedOn, string(h.Unit), b.Received.String(), b.Issued.String(), b.Returned.String(), b.Scrapped.String(), b.OnHand.String(),
			strconv.Itoa(b.PartsMade), strconv.Itoa(b.PartsShipped), string(h.Status), h.StatusNote,
		})
	}
	return writeRows(w, rows)
}
