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

// NormalizeSalaryCurrency canonicalizes common VND/USD currency strings and symbols
// returned by LLMs. Unsupported currencies (e.g. EUR, SGD, JPY) and empty strings return "".
func NormalizeSalaryCurrency(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch s {
	case "VND", "VNĐ", "Đ", "DONG", "VN DONG", "VIETNAM DONG", "VND/MONTH", "VND/THANG", "VND/THÁNG":
		return "VND"
	case "USD", "$", "US$", "USD$", "DOLLAR", "DOLLARS", "USD/MONTH":
		return "USD"
	default:
		return ""
	}
}

var vnCityDiacritics = strings.NewReplacer(
	"à", "a", "á", "a", "ạ", "a", "ả", "a", "ã", "a", "ầ", "a", "ấ", "a", "ậ", "a", "ẩ", "a", "ẫ", "a",
	"ằ", "a", "ắ", "a", "ặ", "a", "ẳ", "a", "ẵ", "a",
	"â", "a", "ă", "a",
	"đ", "d",
	"è", "e", "é", "e", "ẹ", "e", "ẻ", "e", "ẽ", "e", "ề", "e", "ế", "e", "ệ", "e", "ể", "e", "ễ", "e", "ê", "e",
	"ì", "i", "í", "i", "ị", "i", "ỉ", "i", "ĩ", "i",
	"ò", "o", "ó", "o", "ọ", "o", "ỏ", "o", "õ", "o", "ồ", "o", "ố", "o", "ộ", "o", "ổ", "o", "ỗ", "o", "ờ", "o", "ớ", "o", "ợ", "o", "ở", "o", "ỡ", "o", "ô", "o", "ơ", "o",
	"ù", "u", "ú", "u", "ụ", "u", "ủ", "u", "ũ", "u", "ừ", "u", "ứ", "u", "ự", "u", "ử", "u", "ữ", "u", "ư", "u",
	"ỳ", "y", "ý", "y", "ỵ", "y", "ỷ", "y", "ỹ", "y",
)

var (
	cityCountrySuffixRe = regexp.MustCompile(`(?i)(?:\s*[,/\-–—]\s*(?:viet\s*nam|việt\s*nam|vn)|\s*\(\s*(?:viet\s*nam|việt\s*nam|vn)\s*\))\s*$`)
	punctToSpaceRe      = regexp.MustCompile(`[.,/\\\-–—_()\[\]:;]+`)
)

var cityAliases = map[string]string{
	"ha noi":                "Hanoi",
	"hanoi":                 "Hanoi",
	"hn":                    "Hanoi",
	"hanoi city":            "Hanoi",
	"ha noi city":           "Hanoi",
	"tp ha noi":             "Hanoi",
	"thanh pho ha noi":      "Hanoi",
	"ho chi minh":           "Ho Chi Minh",
	"ho chi minh city":      "Ho Chi Minh",
	"tp ho chi minh":        "Ho Chi Minh",
	"thanh pho ho chi minh": "Ho Chi Minh",
	"tp hcm":                "Ho Chi Minh",
	"tphcm":                 "Ho Chi Minh",
	"hcmc":                  "Ho Chi Minh",
	"hcm":                   "Ho Chi Minh",
	"sai gon":               "Ho Chi Minh",
	"saigon":                "Ho Chi Minh",
	"da nang":               "Da Nang",
	"danang":                "Da Nang",
	"da nang city":          "Da Nang",
	"tp da nang":            "Da Nang",
	"thanh pho da nang":     "Da Nang",
	"can tho":               "Can Tho",
	"cantho":                "Can Tho",
	"tp can tho":            "Can Tho",
	"hai phong":             "Hai Phong",
	"haiphong":              "Hai Phong",
	"tp hai phong":          "Hai Phong",
	"bac ninh":              "Bac Ninh",
	"binh duong":            "Binh Duong",
	"dong nai":              "Dong Nai",
	"hung yen":              "Hung Yen",
	"hai duong":             "Hai Duong",
	"quang ninh":            "Quang Ninh",
	"phu tho":               "Phu Tho",
	"ha nam":                "Ha Nam",
	"soc trang":             "Soc Trang",
	"nghe an":               "Nghe An",
	"nha trang":             "Nha Trang",
	"khanh hoa":             "Nha Trang",
	"hue":                   "Hue",
	"thua thien hue":        "Hue",
	"remote":                "Remote",
	"wfh":                   "Remote",
	"work from home":        "Remote",
}

func foldASCIIKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = vnCityDiacritics.Replace(s)
	s = punctToSpaceRe.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

// NormalizeCity canonicalizes Vietnam city/province names and Remote markers into
// consistent English labels (e.g. "Hà Nội" -> "Hanoi", "TP.HCM" -> "Ho Chi Minh").
func NormalizeCity(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for {
		next := strings.TrimSpace(cityCountrySuffixRe.ReplaceAllString(s, ""))
		if next == s {
			break
		}
		s = next
	}
	if s == "" {
		return ""
	}
	key := foldASCIIKey(s)
	if canonical, ok := cityAliases[key]; ok {
		return canonical
	}
	return s
}

func hasWordToken(folded, tok string) bool {
	if folded == "" || tok == "" {
		return false
	}
	return strings.Contains(" "+folded+" ", " "+tok+" ")
}

// NormalizeLevel canonicalizes raw seniority labels into one of:
// Intern, Fresher, Junior, Mid-level, Senior, Lead, Manager, Director.
// Returns "" when raw does not match a recognized seniority level.
func NormalizeLevel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	key := foldASCIIKey(s)
	switch key {
	case "intern", "internship", "trainee", "thuc tap", "thuc tap sinh":
		return "Intern"
	case "fresher", "entry", "entry level", "graduate", "new grad", "moi ra truong":
		return "Fresher"
	case "junior", "jr", "associate":
		return "Junior"
	case "mid", "mid level", "middle", "intermediate", "experienced", "experienced non manager", "non manager", "nhan vien", "chuyen vien":
		return "Mid-level"
	case "senior", "sr", "expert", "specialist":
		return "Senior"
	case "lead", "tech lead", "technical lead", "team lead", "team leader", "leader", "staff", "principal", "architect", "truong nhom":
		return "Lead"
	case "manager", "engineering manager", "em", "head", "supervisor", "quan ly", "truong phong":
		return "Manager"
	case "director", "vp", "vice president", "c level", "cto", "cio", "ceo", "executive", "giam doc":
		return "Director"
	}

	// Strip "non manager" before checking "manager" so "Senior (non-manager)" -> "Senior"
	// and "Experienced (non-manager)" -> "Mid-level" rather than "Manager".
	cleanKey := strings.Join(strings.Fields(strings.ReplaceAll(" "+key+" ", " non manager ", " ")), " ")

	switch {
	case hasWordToken(cleanKey, "intern") || hasWordToken(cleanKey, "internship") || hasWordToken(cleanKey, "thuc tap"):
		return "Intern"
	case hasWordToken(cleanKey, "fresher") || hasWordToken(cleanKey, "entry level") || hasWordToken(cleanKey, "new grad"):
		return "Fresher"
	case hasWordToken(cleanKey, "director") || hasWordToken(cleanKey, "vice president") || hasWordToken(cleanKey, "c level") || hasWordToken(cleanKey, "executive") || hasWordToken(cleanKey, "vp"):
		return "Director"
	case hasWordToken(cleanKey, "manager") || hasWordToken(cleanKey, "supervisor") || hasWordToken(cleanKey, "head") || hasWordToken(cleanKey, "em"):
		return "Manager"
	case hasWordToken(cleanKey, "lead") || hasWordToken(cleanKey, "leader") || hasWordToken(cleanKey, "principal") || hasWordToken(cleanKey, "staff"):
		return "Lead"
	case hasWordToken(cleanKey, "senior") || hasWordToken(cleanKey, "sr"):
		return "Senior"
	case hasWordToken(cleanKey, "mid") || hasWordToken(cleanKey, "middle") || hasWordToken(cleanKey, "mid level") || hasWordToken(cleanKey, "intermediate") || hasWordToken(cleanKey, "experienced"):
		return "Mid-level"
	case hasWordToken(cleanKey, "junior") || hasWordToken(cleanKey, "jr"):
		return "Junior"
	}
	return ""
}
