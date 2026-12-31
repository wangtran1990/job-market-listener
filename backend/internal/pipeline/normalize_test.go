package pipeline

import "testing"

func TestParseNumber(t *testing.T) {
	tests := []struct {
		in      string
		want    float64
		wantErr bool
	}{
		{"", 0, true},
		{"abc", 0, true},
		{"15", 15, false},
		{"15,5", 15.5, false},
		{"1,000", 1000, false},
		{"1.500", 1500, false},
		{"1.234,56", 1234.56, false},
		{"1,234.56", 1234.56, false},
	}
	for _, tc := range tests {
		got, err := parseNumber(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseNumber(%q) expected error", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseNumber(%q) err=%v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseNumber(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestParseSalary(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		min, max float64
		unit     string
		wantErr  bool
	}{
		{"empty", "", 0, 0, "", false},
		{"negotiable", "Thỏa thuận", 0, 0, "", false},
		{"negotiable upper vi", "LƯƠNG THỎA THUẬN", 0, 0, "", false},
		{"vnd range", "15 - 25 triệu", 15, 25, "VND", false},
		{"usd symbols", "$1,500 - $2,000", 1500, 2000, "USD", false},
		{"million vnd", "up to 30 million VND", 30, 30, "VND", false},
		{"billion", "1.5 tỷ", 1.5, 1.5, "VND", false},
		{"swap min max", "25 - 15 triệu", 15, 25, "VND", false},
		{"grouped vnd", "15.000 VND", 15000, 15000, "VND", false},
		{"ambiguous currency", "1000 usd vnd", 0, 0, "", true},
		{"no number", "không có số", 0, 0, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			min, max, unit, err := ParseSalary(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseSalary(%q) expected error", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSalary(%q) err=%v", tc.in, err)
			}
			if min != tc.min || max != tc.max || unit != tc.unit {
				t.Fatalf("ParseSalary(%q) = (%v,%v,%q), want (%v,%v,%q)", tc.in, min, max, unit, tc.min, tc.max, tc.unit)
			}
		})
	}
}

func TestToMonthlyVND(t *testing.T) {
	tests := []struct {
		name             string
		min, max         float64
		currency, period string
		rate             int64
		wantMin, wantMax *int64
		wantErr          bool
	}{
		{"zero negotiable", 0, 0, "VND", "month", 25500, nil, nil, false},
		{"vnd month NOT multiplied by usd rate", 15_000_000, 25_000_000, "VND", "month", 25500, ipr(15_000_000), ipr(25_000_000), false},
		{"vnd year divided by 12", 240_000_000, 360_000_000, "VND", "year", 25500, ipr(20_000_000), ipr(30_000_000), false},
		{"vietnamese year", 120_000_000, 240_000_000, "VND", "năm", 25500, ipr(10_000_000), ipr(20_000_000), false},
		{"usd month multiplied by rate", 1500, 2000, "USD", "month", 25500, ipr(38_250_000), ipr(51_000_000), false},
		{"usd year multiplied and divided by 12", 1200, 2400, "USD", "year", 25000, ipr(2_500_000), ipr(5_000_000), false},
		{"min only vnd", 20_000_000, 0, "VND", "month", 25500, ipr(20_000_000), nil, false},
		{"bad currency", 10, 20, "EUR", "month", 25500, nil, nil, true},
		{"bad rate", 10, 20, "VND", "month", 0, nil, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mn, mx, err := ToMonthlyVND(tc.min, tc.max, tc.currency, tc.period, tc.rate)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("err=%v", err)
			}
			if !eqI64(mn, tc.wantMin) || !eqI64(mx, tc.wantMax) {
				t.Fatalf("got (%v,%v), want (%v,%v)", derefI64(mn), derefI64(mx), derefI64(tc.wantMin), derefI64(tc.wantMax))
			}
		})
	}
}

func TestValidateMetrics(t *testing.T) {
	tests := []struct {
		name    string
		in      map[string]any
		wantErr bool
	}{
		{"empty", map[string]any{}, false},
		{"valid work mode", map[string]any{"work_mode": "remote"}, false},
		{"bad work mode", map[string]any{"work_mode": "bogus"}, true},
		{"valid currency", map[string]any{"salary_currency": "USD"}, false},
		{"bad currency", map[string]any{"salary_currency": "EUR"}, true},
		{"range ok", map[string]any{"salary_min": 5.0, "salary_max": 10.0}, false},
		{"range inverted", map[string]any{"salary_min": 10.0, "salary_max": 5.0}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMetrics(tc.in)
			if tc.wantErr && err == nil {
				t.Fatal("expected error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	// Inverted exp_years should be swapped instead of violating chk_canonical_exp_range.
	m := map[string]any{"exp_years_min": int16(5), "exp_years_max": int16(2)}
	if err := ValidateMetrics(m); err != nil {
		t.Fatalf("inverted exp_years err: %v", err)
	}
	if m["exp_years_min"] != 2 || m["exp_years_max"] != 5 {
		t.Fatalf("exp_years not swapped: min=%v max=%v", m["exp_years_min"], m["exp_years_max"])
	}

	// Negative exp_years should be removed.
	mNeg := map[string]any{"exp_years_min": int16(-1), "exp_years_max": int16(3)}
	if err := ValidateMetrics(mNeg); err != nil {
		t.Fatalf("negative exp_years err: %v", err)
	}
	if _, ok := mNeg["exp_years_min"]; ok {
		t.Fatalf("negative exp_years_min should be removed, got %v", mNeg["exp_years_min"])
	}
}

func ipr(v int64) *int64 { return &v }

func eqI64(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func derefI64(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

func TestNormalizeCity(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"Hà Nội", "Hanoi"},
		{"Ha Noi, Vietnam", "Hanoi"},
		{"HN", "Hanoi"},
		{"Hanoi City (Vietnam)", "Hanoi"},
		{"TP.HCM", "Ho Chi Minh"},
		{"HCMC - Vietnam", "Ho Chi Minh"},
		{"HCM", "Ho Chi Minh"},
		{"Ho Chi Minh City, VN", "Ho Chi Minh"},
		{"Hồ Chí Minh", "Ho Chi Minh"},
		{"Sài Gòn", "Ho Chi Minh"},
		{"Saigon", "Ho Chi Minh"},
		{"Đà Nẵng, Vietnam", "Da Nang"},
		{"Danang", "Da Nang"},
		{"Cần Thơ", "Can Tho"},
		{"Hải Phòng", "Hai Phong"},
		{"Bắc Ninh", "Bac Ninh"},
		{"Bình Dương", "Binh Duong"},
		{"Đồng Nai", "Dong Nai"},
		{"Hưng Yên", "Hung Yen"},
		{"Hải Dương", "Hai Duong"},
		{"Quảng Ninh", "Quang Ninh"},
		{"Phú Thọ", "Phu Tho"},
		{"Hà Nam", "Ha Nam"},
		{"Sóc Trăng", "Soc Trang"},
		{"Nghệ An", "Nghe An"},
		{"Khánh Hòa", "Nha Trang"},
		{"Nha Trang, Vietnam", "Nha Trang"},
		{"Thừa Thiên Huế", "Hue"},
		{"Huế", "Hue"},
		{"Remote", "Remote"},
		{"WFH", "Remote"},
		{"Work from home", "Remote"},
		{"Vung Tau, Vietnam", "Vung Tau"},
	}
	for _, tc := range tests {
		if got := NormalizeCity(tc.in); got != tc.want {
			t.Errorf("NormalizeCity(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeLevel(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"  ", ""},
		{"Intern", "Intern"},
		{"Thực tập sinh", "Intern"},
		{"Fresher", "Fresher"},
		{"Entry-level", "Fresher"},
		{"Junior", "Junior"},
		{"Jr.", "Junior"},
		{"Mid", "Mid-level"},
		{"Middle", "Mid-level"},
		{"Intermediate", "Mid-level"},
		{"Experienced", "Mid-level"},
		{"Experienced (non-manager)", "Mid-level"},
		{"Senior (non-manager)", "Senior"},
		{"Sr.", "Senior"},
		{"Senior", "Senior"},
		{"Tech Lead", "Lead"},
		{"Staff", "Lead"},
		{"Principal", "Lead"},
		{"EM", "Manager"},
		{"Head", "Manager"},
		{"Head of Engineering", "Manager"},
		{"Supervisor", "Manager"},
		{"VP", "Director"},
		{"C-level", "Director"},
		{"Executive", "Director"},
		{"Director", "Director"},
		{"International Specialist", ""},
	}
	for _, tc := range tests {
		if got := NormalizeLevel(tc.in); got != tc.want {
			t.Errorf("NormalizeLevel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeSalaryCurrency(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"VND", "VND"},
		{"vnd", "VND"},
		{"VNĐ", "VND"},
		{"vnđ", "VND"},
		{"đ", "VND"},
		{"Đ", "VND"},
		{"dong", "VND"},
		{"VN Dong", "VND"},
		{"Vietnam Dong", "VND"},
		{"VND/month", "VND"},
		{"VND/thang", "VND"},
		{"VND/tháng", "VND"},
		{"USD", "USD"},
		{"usd", "USD"},
		{"$", "USD"},
		{"US$", "USD"},
		{"USD$", "USD"},
		{"dollar", "USD"},
		{"Dollars", "USD"},
		{"USD/month", "USD"},
		{"EUR", ""},
		{"SGD", ""},
		{"JPY", ""},
		{"GBP", ""},
	}
	for _, tc := range tests {
		if got := NormalizeSalaryCurrency(tc.in); got != tc.want {
			t.Errorf("NormalizeSalaryCurrency(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
