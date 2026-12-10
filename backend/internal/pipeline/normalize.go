// Package pipeline normalization helpers: currency/period/salary parsing
// for Vietnam IT job postings. Pure functions — no I/O.
package pipeline

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// WorkModeWhitelist matches the canonical_jobs CHECK constraint.
var WorkModeWhitelist = map[string]struct{}{
	"remote": {}, "hybrid": {}, "onsite": {}, "unknown": {},
}

// CurrencyWhitelist matches the salary_currency CHECK constraint.
var CurrencyWhitelist = map[string]struct{}{
	"VND": {}, "USD": {},
}

var (
	numRe      = regexp.MustCompile(`\d[\d.,]*`)
	millionRe  = regexp.MustCompile(`(?i)(triệu|million)`)
	billionRe  = regexp.MustCompile(`(?i)(tỷ|billion)`)
	usdRe      = regexp.MustCompile(`(?i)(usd|\$)`)
	vndRe      = regexp.MustCompile(`(?i)(vnd|đ|dong)`)
	yearRe     = regexp.MustCompile(`(?i)(năm|year|annual|per year|/year|/năm)`)
	monthRe    = regexp.MustCompile(`(?i)(tháng|month|per month|/month|/tháng)`)
	negotiable = regexp.MustCompile(`(?i)(thỏa thuận|negotiable|deal|lương thỏa thuận|luong thoa thuan)`)
)

// parseNumber converts a localized number string ("15,5", "1.500", "1,500") to float64.
func parseNumber(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty number")
	}
	// Detect decimal comma vs thousand separator.
	hasDot := strings.Contains(s, ".")
	hasComma := strings.Contains(s, ",")
	if hasDot && hasComma {
		// "1,234.56" or "1.234,56" — decide by last separator.
		lastDot := strings.LastIndex(s, ".")
		lastComma := strings.LastIndex(s, ",")
		if lastComma > lastDot {
			// European: dot is thousand, comma is decimal.
			s = strings.ReplaceAll(s, ".", "")
			s = strings.ReplaceAll(s, ",", ".")
		} else {
			s = strings.ReplaceAll(s, ",", "")
		}
	} else if hasComma && !hasDot {
		// Could be "15,5" (decimal) or "1,000" (thousand). If one comma and 3 digits after -> thousand.
		parts := strings.Split(s, ",")
		if len(parts) == 2 && len(parts[1]) == 3 {
			s = parts[0] + parts[1]
		} else {
			s = strings.ReplaceAll(s, ",", ".")
		}
	} else if hasDot && !hasComma {
		parts := strings.Split(s, ".")
		if len(parts) == 2 && len(parts[1]) == 3 {
			// Likely thousand separator "1.500".
			s = strings.ReplaceAll(s, ".", "")
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("parse number %q: %w", s, err)
	}
	return v, nil
}

// ParseSalary extracts min/max numbers and the currency/unit from a raw salary string.
// Returns unit in {"VND","USD"} and values in the stated unit (e.g. 15-25 for "triệu",
// 1500-2000 for USD). Returns (0,0,"",nil) when unparsable or negotiable.
func ParseSalary(raw string) (min, max float64, unit string, err error) {
	if strings.TrimSpace(raw) == "" {
		return 0, 0, "", nil
	}
	if negotiable.MatchString(raw) {
		return 0, 0, "", nil
	}

	isUSD := usdRe.MatchString(raw)
	isVND := vndRe.MatchString(raw)
	if isUSD && isVND {
		return 0, 0, "", errors.New("ambiguous currency")
	}
	if isUSD {
		unit = "USD"
	} else if isVND || millionRe.MatchString(raw) || billionRe.MatchString(raw) {
		unit = "VND"
	} else {
		// Default to VND for Vietnam postings when no currency marker.
		unit = "VND"
	}

	nums := numRe.FindAllString(raw, -1)
	if len(nums) == 0 {
		return 0, 0, "", errors.New("no number found")
	}
	vals := make([]float64, 0, len(nums))
	for _, n := range nums {
		v, err := parseNumber(n)
		if err != nil {
			continue
		}
		vals = append(vals, v)
	}
	if len(vals) == 0 {
		return 0, 0, "", errors.New("no parseable number")
	}

	min = vals[0]
	max = vals[0]
	if len(vals) > 1 {
		max = vals[1]
	}
	if max < min {
		min, max = max, min
	}
	return min, max, unit, nil
}

// ToMonthlyVND converts a salary range to monthly VND.
// period: "month"|"year"|"". currency: "VND"|"USD".
// nil,nil,nil returned when input is zero (negotiable).
func ToMonthlyVND(min, max float64, currency, period string, usdToVND int64) (minVND, maxVND *int64, err error) {
	if min == 0 && max == 0 {
		return nil, nil, nil
	}
	if currency != "VND" && currency != "USD" {
		return nil, nil, errors.New("invalid currency")
	}
	if usdToVND <= 0 {
		return nil, nil, errors.New("invalid usd_to_vnd rate")
	}

	mult := 1.0
	if currency == "USD" {
		mult = float64(usdToVND)
	}

	// Convert period to monthly.
	periodMult := 1.0
	switch strings.ToLower(strings.TrimSpace(period)) {
	case "", "month", "tháng":
		periodMult = 1.0
	case "year", "năm", "annual":
		periodMult = 1.0 / 12.0
	default:
		periodMult = 1.0
	}

	roundVND := func(v float64) int64 {
		return int64(math.Round(v * mult * periodMult))
	}

	var mn, mx *int64
	if min > 0 {
		mn = ptrI64(roundVND(min))
	}
	if max > 0 {
		mx = ptrI64(roundVND(max))
	}
	if mn != nil && mx != nil && *mn > *mx {
		mn, mx = mx, mn
	}
	return mn, mx, nil
}

// ValidateMetrics checks business rules on extracted metrics (§4.2 Step 1)
// and normalizes exp_years_min / exp_years_max so chk_canonical_exp_range is never violated.
func ValidateMetrics(m map[string]any) error {
	if wm, ok := m["work_mode"].(string); ok && wm != "" {
		if _, ok := WorkModeWhitelist[wm]; !ok {
			return fmt.Errorf("invalid work_mode %q", wm)
		}
	}
	if cur, ok := m["salary_currency"].(string); ok && cur != "" {
		if _, ok := CurrencyWhitelist[cur]; !ok {
			return fmt.Errorf("invalid salary_currency %q", cur)
		}
	}
	smin, _ := m["salary_min"].(float64)
	smax, _ := m["salary_max"].(float64)
	if smin > 0 && smax > 0 && smin > smax {
		return errors.New("salary_min > salary_max")
	}

	emin, hasMin := asInt(m["exp_years_min"])
	emax, hasMax := asInt(m["exp_years_max"])
	if hasMin && emin < 0 {
		delete(m, "exp_years_min")
		hasMin = false
	}
	if hasMax && emax < 0 {
		delete(m, "exp_years_max")
		hasMax = false
	}
	if hasMin && hasMax && emin > emax {
		m["exp_years_min"], m["exp_years_max"] = emax, emin
	}
	return nil
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

func ptrI64(v int64) *int64 { return &v }
