package crawler

import (
	"slices"
	"testing"
)

func TestIsVietnamLocation(t *testing.T) {
	tests := []struct {
		loc     string
		country string
		want    bool
	}{
		{"Ho Chi Minh City, Vietnam", "", true},
		{"Hà Nội", "", true},
		{"District 7, TP.HCM", "", true},
		{"Da Nang / Remote", "", true},
		{"Remote - Vietnam", "", true},
		{"HCMC", "", true},
		{"HN", "", true},
		{"Hanoi", "VN", true},
		{"Global", "vn", true},
		{"Office", "VN", true},
		{"Tegucigalpa, HN", "", false},
		{"Ho Chi Minh", "US", false},
		{"Ho Chi Minh, Vietnam", "US", true},
		{"Singapore", "SG", false},
		{"Vienna, Austria", "AT", false},
		{"Remote - US", "US", false},
		{"Shenzhen, China", "CN", false},
		{"", "", false},
	}
	for _, tc := range tests {
		if got := IsVietnamLocation(tc.loc, tc.country); got != tc.want {
			t.Errorf("IsVietnamLocation(%q, %q) = %v, want %v", tc.loc, tc.country, got, tc.want)
		}
	}
}

func TestExtractVietnamCity(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"Ho Chi Minh City, Vietnam", "Ho Chi Minh"},
		{"District 1, TP.HCM, VN", "Ho Chi Minh"},
		{"Hà Nội, Việt Nam", "Hanoi"},
		{"HN", "Hanoi"},
		{"Tegucigalpa, HN", ""},
		{"Da Nang, Vietnam", "Da Nang"},
		{"Bình Dương", "Binh Duong"},
		{"Khánh Hòa", "Nha Trang"},
		{"Thừa Thiên Huế", "Hue"},
		{"Remote - Vietnam", "Remote"},
		{"Vietnam", ""},
		{"", ""},
	}
	for _, tc := range tests {
		if got := ExtractVietnamCity(tc.in); got != tc.want {
			t.Errorf("ExtractVietnamCity(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsITRole(t *testing.T) {
	tests := []struct {
		title string
		dept  string
		want  bool
	}{
		{"Senior Backend Engineer (Go)", "", true},
		{"Frontend Developer (React)", "Product", true},
		{"QA Automation Engineer", "", true},
		{"DevOps / SRE", "", true},
		{"Machine Learning Scientist", "AI", true},
		{"SAP ABAP Consultant", "", true},
		{"SAP ABAP Consultant", "Finance", true},
		{"UI/UX Designer", "", true},
		{"Product Manager", "", true},
		{"IT Support Specialist", "", true},
		{"Embedded Firmware Engineer", "", true},
		{"Embedded Software Engineer", "Bosch Mobility", true},
		{"AUTOSAR Software Engineer", "Engineering", true},
		{"Cybersecurity Analyst", "", true},
		// Bosch/shared-board factory, manufacturing & physical engineering rejections
		{"Manufacturing Engineer", "Manufacturing", false},
		{"Mechanical Design Engineer", "Engineering", false},
		{"Industrial Engineer", "Plant Operations", false},
		{"Production Engineer", "Production", false},
		{"Production Planner", "Manufacturing", false},
		{"Production Supervisor", "Factory", false},
		{"Maintenance Engineer", "Plant", false},
		{"Plant Engineer", "Operations", false},
		{"Process Engineer", "Manufacturing", false},
		{"Tooling Engineer", "Plant", false},
		{"EHS Specialist", "EHS", false},
		{"HSE Engineer", "Safety", false},
		{"Civil Engineer", "Infrastructure", false},
		{"Chemical Engineer", "R&D", false},
		{"Supplier Quality Engineer", "Quality", false},
		{"Manufacturing Quality Engineer", "Quality", false},
		{"Material Planner", "Supply Chain", false},
		{"Factory Operations Engineer", "Manufacturing", false},
		{"Assembly Line Engineer", "Production", false},
		{"Field Service Engineer", "Service", false},
		{"Sales Engineer", "Sales", false},
		{"Quality Engineer", "Manufacturing", false},
		// General non-IT rejections
		{"GrabFood Driver Partner", "Operations", false},
		{"Warehouse Operations Lead", "Logistics", false},
		{"Senior Accountant", "Finance", false},
		{"Legal Counsel", "Legal", false},
		{"HRBP", "Engineering", false},
		{"Technical Recruiter", "Engineering", false},
		{"Talent Acquisition Specialist", "People", false},
		{"Sales Executive", "Commercial", false},
		{"Business Development Manager", "Growth", false},
		{"Marketing Manager", "Marketing", false},
		{"Customer Service Representative", "Support", false},
		{"Supply Chain Analyst", "Operations", false},
		{"Vietnam Talent Community", "Engineering", false},
		{"Bilingual Career Opportunities", "", false},
		{"Store Manager", "Retail", false},
		{"Nurse", "Healthcare", false},
		{"Executive Assistant", "Engineering", false},
	}
	for _, tc := range tests {
		if got := IsITRole(tc.title, tc.dept); got != tc.want {
			t.Errorf("IsITRole(%q, %q) = %v, want %v", tc.title, tc.dept, got, tc.want)
		}
	}
}

func TestParseBoardListAndTruncateRunes(t *testing.T) {
	defaults := []string{"axon", "opswat"}
	if got := ParseBoardList("", defaults); !slices.Equal(got, defaults) {
		t.Errorf("empty raw = %v, want %v", got, defaults)
	}
	if got := ParseBoardList(" Grab , BoschGroup, Grab , ", defaults); !slices.Equal(got, []string{"Grab", "BoschGroup"}) {
		t.Errorf("parsed = %v, want [Grab BoschGroup]", got)
	}
	if got := TruncateRunes("Tiếng Việt", 5); got != "Tiếng" {
		t.Errorf("TruncateRunes = %q, want %q", got, "Tiếng")
	}
	if got := TruncateRunes("abc", 10); got != "abc" {
		t.Errorf("TruncateRunes short = %q, want abc", got)
	}
	if got := TruncateRunes("abc", 0); got != "" {
		t.Errorf("TruncateRunes zero = %q, want empty", got)
	}
}
