package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"io"
	"os"
	"strings"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/heat-number-material-traceability-ledger/internal/trace"
)

// certificateCSP lets the printable certificate carry its own inline style
// and nothing else: no script, no outside resource.
const certificateCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'none'"

var certificateTemplate = template.Must(template.New("cert").Funcs(template.FuncMap{
	"link": func(link func(trace.CertFile) string, f *trace.CertFile) string { return link(*f) },
	"short": func(s string) string {
		if len(s) > 12 {
			return s[:12]
		}
		return s
	},
}).Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Material traceability certificate {{.C.Shipment.ShipNo}}</title>
<style>
body{font:14px/1.45 -apple-system,"Segoe UI",Roboto,Helvetica,Arial,sans-serif;color:#111;margin:32px auto;max-width:1000px;padding:0 20px}
h1{font-size:20px;margin:0 0 4px}.co{color:#444;margin:0 0 18px;white-space:pre-line}
dl{display:grid;grid-template-columns:repeat(4,auto 1fr);gap:4px 12px;margin:16px 0}dt{color:#555}dd{margin:0;font-weight:600}
table{width:100%;border-collapse:collapse;margin:16px 0;font-size:13px}th,td{border:1px solid #bbb;padding:6px;text-align:left;vertical-align:top}
th{background:#f1f1f1}td.n{text-align:right;font-variant-numeric:tabular-nums}code{font-size:11px;word-break:break-all}
.warn{border:2px solid #b91c1c;padding:10px 14px;margin:16px 0}.warn h2{color:#b91c1c;font-size:15px;margin:0 0 6px}
.sig{display:grid;grid-template-columns:1fr 1fr;gap:40px;margin-top:48px}.sig div{border-top:1px solid #333;padding-top:6px}
.foot{color:#666;font-size:11px;margin-top:28px}
@media print{body{margin:0}a{color:#111;text-decoration:none}}
</style>
</head>
<body>
<h1>Material traceability certificate</h1>
<p class="co">{{if .C.Settings.Company}}{{.C.Settings.Company}}{{else}}(set your company name under Settings){{end}}{{if .C.Settings.Address}}
{{.C.Settings.Address}}{{end}}</p>
<dl>
<dt>Shipment</dt><dd>{{.C.Shipment.ShipNo}}</dd>
<dt>Shipped</dt><dd>{{.C.Shipment.ShippedOn}}</dd>
<dt>Customer</dt><dd>{{.C.Job.Customer}}</dd>
<dt>Customer PO</dt><dd>{{.C.Job.CustomerPO}}</dd>
<dt>Part number</dt><dd>{{.C.Job.PartNo}}{{if .C.Job.PartRev}} rev {{.C.Job.PartRev}}{{end}}</dd>
<dt>Our job</dt><dd>{{.C.Job.JobNo}}</dd>
<dt>Quantity</dt><dd>{{.C.TotalParts}} parts</dd>
<dt>Document</dt><dd>{{.C.Shipment.DocRef}}</dd>
</dl>
{{if not .C.Clean}}<div class="warn"><h2>Not clean — review before signing</h2><ul>{{range .C.Warnings}}<li>{{.}}</li>{{end}}</ul></div>{{end}}
<table>
<thead><tr><th>Parts</th><th>Heat / lot</th><th>Material</th><th>Mill</th><th>Mill certificate</th><th>EN 10204</th><th>Certificate file (SHA-256)</th></tr></thead>
<tbody>
{{range .C.Lines}}<tr>
<td class="n">{{.Parts}}</td>
<td>{{.Heat.HeatNo}}{{if .Heat.LotNo}}<br>lot {{.Heat.LotNo}}{{end}}</td>
<td>{{.Heat.Grade}}{{if .Heat.Form}}<br>{{.Heat.Form}}{{end}}{{if .Heat.Size}} {{.Heat.Size}}{{end}}</td>
<td>{{.Heat.Mill}}{{if .Heat.Supplier}}<br>via {{.Heat.Supplier}}{{end}}</td>
<td>{{.Heat.CertNo}}{{if .Heat.CertDate}}<br>{{.Heat.CertDate}}{{end}}</td>
<td>{{.Heat.CertType}}</td>
<td>{{if .Heat.Cert}}<a href="{{link $.Link .Heat.Cert}}">{{.Heat.Cert.Name}}</a><br><code>{{.Heat.Cert.SHA256}}</code>{{else if .Heat.CertRef}}paper: {{.Heat.CertRef}}{{else}}none on file{{end}}</td>
</tr>{{end}}
</tbody>
</table>
<p>We certify that the {{.C.TotalParts}} parts in this shipment were manufactured from the material heats listed above, as recorded in our material traceability ledger, and that the mill certificate for each heat is retained by us{{if .C.RetainUntil}} until at least {{.C.RetainUntil}}{{end}}. A SHA-256 fingerprint identifies each retained certificate file exactly.</p>
<div class="sig">
<div>{{.C.Settings.Signatory}}<br>{{.C.Settings.SignatoryRole}}</div>
<div>Date {{.C.Issued}}</div>
</div>
<p class="foot">Prepared with the Open MSME heat-number material traceability ledger. This certificate states the traceability recorded in the issuer's ledger; it does not restate or replace the mill's own test results, which are in the certificates referenced.</p>
</body>
</html>
`))

// renderCertificate writes the printable certificate. link says where each
// mill certificate file can be opened from: the local API when served, a
// relative path inside the zip pack.
func renderCertificate(w io.Writer, c trace.Certificate, link func(trace.CertFile) string) error {
	return certificateTemplate.Execute(w, struct {
		C    trace.Certificate
		Link func(trace.CertFile) string
	}{c, link})
}

// packName is where a mill certificate sits inside a shipment's pack.
func packName(heatNo string, f trace.CertFile) string {
	ext := certTypes[f.ContentType]
	return "mill-certificates/" + fileSafe(heatNo) + "-" + f.SHA256[:8] + ext
}

// buildPack writes the zip that goes to the customer with a shipment: the
// certificate as HTML and CSV, every mill certificate behind it, and a
// manifest of SHA-256 sums so the receiver can verify each file.
func buildPack(w io.Writer, c trace.Certificate, certPath func(string) (string, error)) error {
	zw := zip.NewWriter(w)
	modified := time.Now()
	add := func(name string, data []byte) error {
		f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modified})
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}

	var manifest strings.Builder
	manifest.WriteString("Traceability pack for shipment " + c.Shipment.ShipNo + "\nSHA-256 of every file in this pack:\n\n")
	sum := func(name string, data []byte) {
		h := sha256.Sum256(data)
		fmt.Fprintf(&manifest, "%s  %s\n", hex.EncodeToString(h[:]), name)
	}

	done := map[string]bool{}
	for _, line := range c.Lines {
		f := line.Heat.Cert
		if f == nil || done[f.SHA256] {
			continue
		}
		done[f.SHA256] = true
		path, err := certPath(f.SHA256)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("the mill certificate for heat %s is missing from the certificates folder: %w", line.Heat.HeatNo, err)
		}
		if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != f.SHA256 {
			return fmt.Errorf("the mill certificate for heat %s has changed on disk since it was attached", line.Heat.HeatNo)
		}
		name := packName(line.Heat.HeatNo, *f)
		if err := add(name, data); err != nil {
			return err
		}
		sum(name, data)
	}

	var page bytes.Buffer
	heatOf := map[string]string{}
	for _, line := range c.Lines {
		if line.Heat.Cert != nil {
			heatOf[line.Heat.Cert.SHA256] = line.Heat.HeatNo
		}
	}
	if err := renderCertificate(&page, c, func(f trace.CertFile) string { return packName(heatOf[f.SHA256], f) }); err != nil {
		return err
	}
	if err := add("traceability-certificate.html", page.Bytes()); err != nil {
		return err
	}
	sum("traceability-certificate.html", page.Bytes())

	var table bytes.Buffer
	if err := trace.WriteCertificateCSV(&table, c); err != nil {
		return err
	}
	if err := add("traceability.csv", table.Bytes()); err != nil {
		return err
	}
	sum("traceability.csv", table.Bytes())

	if err := add("SHA256SUMS.txt", []byte(manifest.String())); err != nil {
		return err
	}
	return zw.Close()
}

// fileSafe keeps letters, digits, dot, dash and underscore, so a shipment or
// heat number can become part of a file name on any system.
func fileSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "unnamed"
	}
	return out
}

// asciiName is a file name fit for a Content-Disposition header.
func asciiName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}
