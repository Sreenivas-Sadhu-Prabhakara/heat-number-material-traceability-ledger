# Heat-Number Material Traceability Ledger

A free, single-binary tool for machine shops that keeps the chain from a **heat of raw material and its mill certificate**, through the **jobs** that consumed it, to the **shipments** the finished parts left in. Every shipment gets a **traceability certificate** and a **pack of the retained mill certificates** behind it. When a mill recalls a heat or a customer finds a bad part, one click shows every job, shipment and customer that heat reached.

It runs on your own machine, serves a small web interface from the binary itself, and keeps everything in one local JSON file plus a folder of certificate files beside it. Nothing is sent anywhere.

Part of **[Open MSME](https://sreenivas-sadhu-prabhakara.github.io/openmsme/)**, a set of free, open-source tools for micro and small businesses in India and the Philippines. Explainer page: <https://sreenivas-sadhu-prabhakara.github.io/heat-number-material-traceability-ledger/>

## What it does

Bar arrives with a heat number stamped on it and a mill test certificate in the envelope. The link between the two survives until the bar is cut, the offcut goes back on the rack, and the job card says only "SS316L". Months later the mill writes to say that heat was out of spec, or an aerospace customer asks for the certificate behind lot 7, and the spreadsheet has no answer.

This ledger keeps the answer at each step:

1. **Receive** — log each heat (heat number, lot, mill, grade, form, size, supplier, PO, quantity) with its certificate number, EN 10204 type and date. Attach the certificate file (PDF, PNG or JPEG). It is stored under its **SHA-256 fingerprint**, so the copy you hand over in ten years can be proved to be the one that came with the steel. Every new heat starts in **quarantine**.
2. **Review and release** — a heat is released to the floor only when it has a certificate number, an EN 10204 type, the certificate itself (attached, or a note of where the paper is kept), and three checks: the heat marking on the material matches the certificate, the grade matches the purchase order, and the chemistry and mechanical results have been reviewed. A heat can be put on **hold** or **rejected** with a reason.
3. **Issue and make** — issue material from a heat to a job, return what comes back, scrap what is written off, and count the finished parts made from each heat on each job. The ledger refuses to issue a heat that is not released, whose grade is not the job's grade, or whose EN 10204 type is weaker than the customer accepts. It also refuses to issue more than is on hand.
4. **Ship and certify** — record a shipment. Parts are taken oldest heat first, or you choose the heats. No heat can ship more parts on a job than were made from it on that job. Each shipment produces:
   - a printable **traceability certificate** (HTML) listing every heat in the shipment with its mill, grade, certificate number, EN 10204 type and certificate fingerprint;
   - a **CSV** of the same, for a customer portal;
   - a **trace pack (zip)** containing the certificate, the CSV, every mill certificate behind it, and a `SHA256SUMS.txt` manifest. The pack re-checks each certificate's fingerprint before building and refuses if a file has changed on disk.
5. **Trace forward** — type part of a heat or lot number and see each job that drew it, the parts made, each shipment that carried them, each customer they reached, and what is still in the shop. This is the list to work from when a mill recalls a heat or a customer finds a bad part.
6. **Retention** — every certificate shows the date until which it should be kept: the retention period after the last shipment that carried its heat.

**The ledger cannot be left in an inconsistent state.** Each edit is applied to a copy, the whole ledger is re-checked (no heat overdrawn, no job returning more than it drew, no parts made from a heat the job never drew, no shipment carrying more parts from a heat than were made), and the copy is kept only if it passes. A deletion that would leave shipped parts without a heat is refused. Once material from a heat has moved, its heat number, lot, mill, grade and unit are locked. Changing the certificate number or type of a released heat sends it back to quarantine.

If a heat goes on hold after its parts have shipped, the parts stay on record. The certificate for every affected shipment then flags the heat in red, so nobody signs one without seeing the problem.

## Who it's for

Machine shops and fabricators in **India** and the **Philippines** making parts for automotive, aerospace, oil and gas, or defence customers, where every part must trace to a mill certificate. Typical users are a tier-2 or tier-3 supplier with one quality person, or none, who today does this in a spreadsheet and a box file.

## The named rules it implements

| What the tool does | Named source | How it is used |
| --- | --- | --- |
| Records each heat's inspection document type as 2.1, 2.2, 3.1 or 3.2 | **EN 10204** (Metallic products — Types of inspection documents) | The four designations are the standard's. 3.1 is the inspection certificate validated by the manufacturer's authorised inspection representative, who is independent of manufacturing. 3.2 is also validated by the purchaser's (or a named third party's) representative. |
| Refuses to issue a heat whose document type is weaker than the job requires | EN 10204 types, ordered 2.1 < 2.2 < 3.1 < 3.2 | This ordering, where a 3.2 satisfies a 3.1 requirement, is the usual reading, **not a rule the standard writes for your contract**. Your customer's PO or drawing decides what is acceptable. Set each job's minimum to match it. |
| Keeps material and certificate records per part number per customer, and produces them per shipment | **Customer PPAP** (the AIAG Production Part Approval Process, as your customer specifies it) | PPAP submissions include material records. This tool supplies the traceability records and certificate files for them. It does **not** produce a PPAP submission, a PSW or any other PPAP element. Your customer's requirements manual decides what is needed. |
| Keeps mill certificates for a retention period after the last shipment | Customer and contract requirements | The default is **10 years**, a convention of this tool, **not a rule**. Check current rules: customers and sectors (aerospace, defence, pressure equipment) set their own periods. The figure is editable under Settings. |

The tool cites no clause numbers and no rates. Anything it could not state with confidence is a setting you can change.

## Install and run

You need Go 1.25 or later. The tool uses only the Go standard library.

```sh
git clone https://github.com/Sreenivas-Sadhu-Prabhakara/heat-number-material-traceability-ledger
cd heat-number-material-traceability-ledger

go run .                       # or: go build && ./heat-number-material-traceability-ledger
# open http://127.0.0.1:8080/

# another port or data file
./heat-number-material-traceability-ledger -addr 127.0.0.1:8137 -data ~/qa/trace-data.json

# checks
gofmt -l . && go vet ./... && go test ./...
```

The tool binds to the loopback address, so other machines on your network cannot reach it unless you change `-addr`.

**What it stores:** the ledger in the `-data` file (default `./heat-number-material-traceability-ledger-data.json`), and certificate files in a folder beside it with `-certs` added to the name. Both are written owner-only and atomically. To back up, copy both together.

**API:** the interface is a thin client over a local JSON API. Endpoints include `GET /api/state`, `POST /api/heats`, `POST /api/heats/{id}/status`, `POST /api/heats/{id}/cert`, `GET /api/heats/{id}/trace`, `POST /api/jobs`, `POST /api/movements`, `POST /api/shipments`, `GET /api/shipments/{id}/certificate.html|.csv`, `GET /api/shipments/{id}/pack.zip` and `GET /api/heats.csv`. Write requests must carry the header `X-Ledger: 1`, so a page in another browser tab cannot post into the ledger.

## Scope and accuracy: what it does NOT do

- **It does not read mill certificates.** It does not extract or check chemistry or mechanical values against a specification. A person ticks "results reviewed" after reading the certificate. The tool records that someone did, and when.
- **It does not produce PPAP documents**, first-article reports, a Part Submission Warrant, or any customer-specific form. Its certificate states the traceability your ledger records. It does not restate or replace the mill's own test results.
- **It traces to the heat per job, not to the serial number.** If your customer needs serial-level traceability (which serial came from which bar), record serial ranges in the movement or shipment notes. Per-serial tracking is not built in.
- **It treats each job as one part number** from heats of one grade. Assemblies made from several materials need one job per component.
- **Scrap is written off stock.** Machining loss inside a job is part of what was issued to that job. It is not tracked separately.
- **Mass balance is only as good as what is recorded.** The tool cannot see a bar that left the rack without an issue entry.
- **One user, one machine.** There are no accounts, no audit log of who made each edit, and no electronic signature. The certificate has a signature line for a wet or digital signature applied outside the tool.
- **Write protection is by header.** The loopback-only binding and the required header stop casual cross-site posts. Do not expose the tool on a shared network without a proper authenticating proxy in front of it.
- **EN 10204 type ordering, the 10-year retention default and grade matching** (case- and space-insensitive, so `316` is not `316L`) are this tool's conventions. Each is stated in the interface and can be changed per job or in Settings.

It is not legal or quality-system advice. Confirm your customer's requirements in their purchase order, drawing and supplier quality manual.

## Layout

```
main.go             flags, listener, embedded UI
server.go           JSON API (stdlib net/http)
certificate.go      printable certificate (html/template) and trace pack (archive/zip)
store.go            one JSON file + content-addressed certificate folder, atomic writes
internal/trace/     the ledger: heats, jobs, movements, shipments, balances, traces (pure, tested)
web/                the local interface
docs/               the GitHub Pages explainer
```

## Licence

MIT. See [LICENSE](LICENSE).
