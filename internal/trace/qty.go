package trace

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Qty is a quantity of material in thousandths of the heat's unit: 12.5 kg is
// 12500, 3 m of bar is 3000, 40 pieces is 40000. Material is weighed and cut
// in decimals, and a ledger that adds 0.1 kg ten times has to come to exactly
// 1 kg, so quantities are whole integers and never binary floats.
type Qty int64

// maxQty keeps a mistyped quantity from overflowing a sum: a trillion units of
// anything is not a heat of steel.
const maxQty Qty = 1_000_000_000_000_000

// ParseQty reads a non-negative decimal with at most three places, such as
// "12", "12.5" or "0.125". Commas used as thousands separators are ignored.
func ParseQty(raw string) (Qty, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	if s == "" {
		return 0, errors.New("a quantity is required")
	}
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("%q: a quantity cannot be negative", raw)
	}
	whole, frac, hasDot := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	if hasDot && frac == "" {
		return 0, fmt.Errorf("%q is not a quantity", raw)
	}
	if len(frac) > 3 {
		return 0, fmt.Errorf("%q: quantities are kept to three decimal places", raw)
	}
	for _, part := range []string{whole, frac} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return 0, fmt.Errorf("%q is not a quantity", raw)
			}
		}
	}
	if len(whole) > 15 {
		return 0, fmt.Errorf("%q is too large to be a quantity", raw)
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a quantity", raw)
	}
	frac = (frac + "000")[:3]
	f, _ := strconv.ParseInt(frac, 10, 64)
	q := Qty(w*1000 + f)
	if q > maxQty {
		return 0, fmt.Errorf("%q is too large to be a quantity", raw)
	}
	return q, nil
}

// String prints the quantity with as few decimals as it needs: 12500 is
// "12.5", 3000 is "3", 125 is "0.125".
func (q Qty) String() string {
	sign := ""
	if q < 0 {
		sign, q = "-", -q
	}
	s := strconv.FormatInt(int64(q/1000), 10)
	if frac := int64(q % 1000); frac != 0 {
		s += "." + strings.TrimRight(fmt.Sprintf("%03d", frac), "0")
	}
	return sign + s
}

// MarshalJSON writes the quantity as a decimal string, so the interface and
// any export show exactly what is stored.
func (q Qty) MarshalJSON() ([]byte, error) { return json.Marshal(q.String()) }

// UnmarshalJSON accepts the decimal string written by MarshalJSON, or a bare
// JSON number written by hand (read as text, never through a float).
func (q *Qty) UnmarshalJSON(raw []byte) error {
	text := strings.TrimSpace(string(raw))
	if text == "null" {
		*q = 0
		return nil
	}
	if strings.HasPrefix(text, `"`) {
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
	}
	if strings.TrimSpace(text) == "" {
		*q = 0
		return nil
	}
	negative := strings.HasPrefix(strings.TrimSpace(text), "-")
	parsed, err := ParseQty(strings.TrimPrefix(strings.TrimSpace(text), "-"))
	if err != nil {
		return err
	}
	if negative {
		parsed = -parsed
	}
	*q = parsed
	return nil
}
