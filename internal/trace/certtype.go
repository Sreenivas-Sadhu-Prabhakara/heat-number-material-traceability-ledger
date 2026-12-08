package trace

import (
	"fmt"
	"strings"
)

// CertType is the type of inspection document a mill supplied with a heat, in
// the designations of EN 10204 (Metallic products — Types of inspection
// documents).
type CertType string

const (
	CertNone CertType = ""
	Cert21   CertType = "2.1" // declaration of compliance with the order, no test results
	Cert22   CertType = "2.2" // test report: non-specific inspection results
	Cert31   CertType = "3.1" // inspection certificate: specific inspection, validated by the manufacturer's authorised inspection representative independent of manufacturing
	Cert32   CertType = "3.2" // inspection certificate validated by both the manufacturer's and the purchaser's (or a named third party's) representative
)

// AllCertTypes lists the types weakest first, as the interface offers them.
func AllCertTypes() []CertType { return []CertType{Cert21, Cert22, Cert31, Cert32} }

// Label describes a type in a few words.
func (c CertType) Label() string {
	switch c {
	case Cert21:
		return "EN 10204 2.1 — declaration of compliance"
	case Cert22:
		return "EN 10204 2.2 — test report"
	case Cert31:
		return "EN 10204 3.1 — inspection certificate"
	case Cert32:
		return "EN 10204 3.2 — inspection certificate, purchaser-witnessed"
	case CertNone:
		return "no requirement"
	}
	return string(c)
}

func (c CertType) rank() int {
	switch c {
	case Cert21:
		return 1
	case Cert22:
		return 2
	case Cert31:
		return 3
	case Cert32:
		return 4
	}
	return 0
}

// Meets reports whether a document of type c satisfies a requirement of type
// min. The ordering 2.1 < 2.2 < 3.1 < 3.2 is the usual reading — a 3.2 carries
// everything a 3.1 does plus the purchaser's validation — but a purchase order
// can say otherwise, and the README says so. An empty requirement is met by
// anything, including no certificate at all.
func (c CertType) Meets(min CertType) bool {
	if min == CertNone {
		return true
	}
	return c.rank() >= min.rank()
}

// ParseCertType reads "3.1", "EN 10204 3.1", "3.1 cert" and the like.
func ParseCertType(raw string) (CertType, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "EN")
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "10204"))
	s = strings.TrimPrefix(s, "TYPE")
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(s), "CERT"), "CERTIFICATE"))
	s = strings.TrimSpace(s)
	if s == "" {
		return CertNone, nil
	}
	for _, c := range AllCertTypes() {
		if s == string(c) || s == strings.ReplaceAll(string(c), ".", "") {
			return c, nil
		}
	}
	return CertNone, fmt.Errorf("%q is not an EN 10204 type: use 2.1, 2.2, 3.1 or 3.2", raw)
}
