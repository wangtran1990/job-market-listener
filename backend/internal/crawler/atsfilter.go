package crawler

import (
	"regexp"
	"strings"
	"time"
)

// DefaultMaxATSPostingAge skips abandoned/zombie ATS postings older than 180 days.
const DefaultMaxATSPostingAge = 180 * 24 * time.Hour

// IsRecentPosting reports whether postedAt is within maxAge of the current UTC time.
func IsRecentPosting(postedAt *time.Time, maxAge time.Duration) bool {
	return IsRecentPostingAt(postedAt, time.Now().UTC(), maxAge)
}

// IsRecentPostingAt reports whether postedAt is nil, maxAge <= 0, or postedAt is within maxAge of now.
func IsRecentPostingAt(postedAt *time.Time, now time.Time, maxAge time.Duration) bool {
	if postedAt == nil || maxAge <= 0 {
		return true
	}
	return now.Sub(*postedAt) <= maxAge
}

var atsPunctRe = regexp.MustCompile(`[^a-z0-9]+`)

func foldATSText(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = vietnameseDiacritics.Replace(s)
	return strings.Join(strings.Fields(atsPunctRe.ReplaceAllString(s, " ")), " ")
}

func hasToken(folded, tok string) bool {
	if folded == "" || tok == "" {
		return false
	}
	return strings.Contains(" "+folded+" ", " "+tok+" ")
}

type cityPattern struct {
	canonical string
	phrases   []string
}

var vietnamCityPatterns = []cityPattern{
	{canonical: "Ho Chi Minh", phrases: []string{"ho chi minh", "hcmc", "tphcm", "tp hcm", "hcm", "sai gon", "saigon"}},
	{canonical: "Hanoi", phrases: []string{"ha noi", "hanoi"}},
	{canonical: "Da Nang", phrases: []string{"da nang", "danang"}},
	{canonical: "Can Tho", phrases: []string{"can tho", "cantho"}},
	{canonical: "Hai Phong", phrases: []string{"hai phong", "haiphong"}},
	{canonical: "Bac Ninh", phrases: []string{"bac ninh"}},
	{canonical: "Binh Duong", phrases: []string{"binh duong"}},
	{canonical: "Dong Nai", phrases: []string{"dong nai"}},
	{canonical: "Hung Yen", phrases: []string{"hung yen"}},
	{canonical: "Hai Duong", phrases: []string{"hai duong"}},
	{canonical: "Quang Ninh", phrases: []string{"quang ninh"}},
	{canonical: "Phu Tho", phrases: []string{"phu tho"}},
	{canonical: "Ha Nam", phrases: []string{"ha nam"}},
	{canonical: "Soc Trang", phrases: []string{"soc trang"}},
	{canonical: "Nghe An", phrases: []string{"nghe an"}},
	{canonical: "Nha Trang", phrases: []string{"nha trang", "khanh hoa"}},
	{canonical: "Hue", phrases: []string{"thua thien hue", "hue"}},
}

func isVietnamCountryCode(cc string) bool {
	cc = strings.ToLower(strings.TrimSpace(cc))
	return cc == "vn" || cc == "vnm" || cc == "vietnam" || cc == "viet nam"
}

func hasExplicitVietnamName(folded string) bool {
	return hasToken(folded, "vietnam") || hasToken(folded, "viet nam")
}

// IsVietnamLocation returns true when the location string or ISO country code refers to Vietnam.
func IsVietnamLocation(location, countryCode string) bool {
	cc := strings.TrimSpace(countryCode)
	if cc != "" {
		if isVietnamCountryCode(cc) {
			return true
		}
		// Non-empty non-VN country code: reject unless location explicitly names Vietnam.
		return hasExplicitVietnamName(foldATSText(location))
	}

	folded := foldATSText(location)
	if folded == "" {
		return false
	}
	if hasExplicitVietnamName(folded) || hasToken(folded, "vn") {
		return true
	}
	// Bare "hn" is accepted only as a standalone token (avoiding Honduras "Tegucigalpa, HN").
	if folded == "hn" {
		return true
	}
	for _, cp := range vietnamCityPatterns {
		for _, ph := range cp.phrases {
			if hasToken(folded, ph) {
				return true
			}
		}
	}
	return false
}

// ExtractVietnamCity extracts a canonical English Vietnam city name (or "Remote") from a raw ATS location string.
func ExtractVietnamCity(rawLocation string) string {
	folded := foldATSText(rawLocation)
	if folded == "" {
		return ""
	}
	if folded == "hn" || (hasToken(folded, "hn") && (hasExplicitVietnamName(folded) || hasToken(folded, "vn"))) {
		return "Hanoi"
	}
	for _, cp := range vietnamCityPatterns {
		for _, ph := range cp.phrases {
			if hasToken(folded, ph) {
				return cp.canonical
			}
		}
	}
	if hasToken(folded, "remote") || hasToken(folded, "wfh") || hasToken(folded, "work from home") {
		return "Remote"
	}
	return ""
}

// nonITTitleBlocklist rejects explicitly non-IT and factory/manufacturing/physical engineering roles
// commonly hosted on shared company ATS boards (e.g., Bosch, Grab).
var nonITTitleBlocklist = []string{
	"driver",
	"rider",
	"warehouse",
	"accountant",
	"bookkeeper",
	"legal",
	"counsel",
	"hrbp",
	"recruiter",
	"talent acquisition",
	"receptionist",
	"facility",
	"sales executive",
	"sales intern",
	"sales engineer",
	"sales development",
	"academic partnerships",
	"territory ecosystem",
	"business development",
	"store manager",
	"chef",
	"nurse",
	"marketing",
	"customer service",
	"supply chain",
	"procurement",
	"logistics",
	"talent community",
	"bilingual career opportunities",
	"manufacturing",
	"mechanical",
	"industrial engineer",
	"production engineer",
	"production planner",
	"production supervisor",
	"maintenance engineer",
	"plant engineer",
	"process engineer",
	"tooling",
	"ehs",
	"hse",
	"civil engineer",
	"chemical engineer",
	"supplier quality",
	"manufacturing quality",
	"material planner",
	"factory",
	"assembly",
	"field service",
}

// nonITGenericTitles prevents non-tech roles inside an Engineering department from slipping through.
var nonITGenericTitles = []string{
	"executive assistant",
	"administrative assistant",
	"office manager",
	"payroll",
	"finance",
	"human resources",
	"people partner",
}

// nonITDepartmentBlocklist flags departments where generic titles like "Quality Engineer"
// are physical/non-IT unless the title explicitly names a software/IT/embedded discipline.
var nonITDepartmentBlocklist = []string{
	"manufacturing",
	"plant",
	"production",
	"supply chain",
	"logistics",
	"procurement",
	"warehouse",
	"human resources",
	"hr",
	"finance",
	"accounting",
	"sales",
	"legal",
	"ehs",
	"hse",
}

// strongSoftwareTitleKeywords identify unambiguous IT/software/embedded roles even inside
// a cross-functional or business department (e.g., SAP ABAP Consultant in Finance).
var strongSoftwareTitleKeywords = []string{
	"software",
	"developer",
	"programmer",
	"backend",
	"back end",
	"frontend",
	"front end",
	"fullstack",
	"full stack",
	"embedded",
	"firmware",
	"autosar",
	"devops",
	"devsecops",
	"sre",
	"site reliability",
	"cloud",
	"kubernetes",
	"data engineer",
	"data scientist",
	"data analyst",
	"machine learning",
	"mlops",
	"cybersecurity",
	"infosec",
	"appsec",
	"qa automation",
	"test automation",
	"sdet",
	"sap",
	"abap",
	"erp",
	"salesforce",
	"servicenow",
	"it support",
	"it helpdesk",
	"it operations",
	"sysadmin",
	"system administrator",
	"network engineer",
	"dba",
	"database administrator",
	"ui ux",
	"ux designer",
	"ui designer",
	"product manager",
	"product owner",
	"scrum master",
}

var itRoleKeywords = []string{
	"software",
	"engineer",
	"engineering",
	"developer",
	"programmer",
	"coder",
	"backend",
	"back end",
	"frontend",
	"front end",
	"fullstack",
	"full stack",
	"mobile",
	"ios",
	"android",
	"flutter",
	"react",
	"angular",
	"vue",
	"golang",
	"java",
	"python",
	"dotnet",
	"net developer",
	"node",
	"php",
	"ruby",
	"rust",
	"scala",
	"embedded",
	"firmware",
	"autosar",
	"devops",
	"devsecops",
	"sre",
	"site reliability",
	"platform",
	"infrastructure",
	"cloud",
	"kubernetes",
	"aws",
	"azure",
	"gcp",
	"data",
	"analytics",
	"bi developer",
	"machine learning",
	"mlops",
	"deep learning",
	"artificial intelligence",
	"ai",
	"llm",
	"nlp",
	"computer vision",
	"research scientist",
	"applied scientist",
	"security",
	"cybersecurity",
	"infosec",
	"appsec",
	"pentest",
	"soc analyst",
	"qa",
	"quality assurance",
	"qc",
	"sdet",
	"test automation",
	"automation tester",
	"manual tester",
	"tester",
	"sap",
	"abap",
	"erp",
	"salesforce",
	"servicenow",
	"odoo",
	"dynamics 365",
	"product manager",
	"product owner",
	"product designer",
	"product analyst",
	"technical product",
	"ui ux",
	"ux",
	"ui designer",
	"ux designer",
	"interaction designer",
	"design system",
	"scrum master",
	"agile coach",
	"solutions architect",
	"solution architect",
	"enterprise architect",
	"system architect",
	"technical architect",
	"tech lead",
	"technical lead",
	"engineering manager",
	"cto",
	"vp of engineering",
	"it support",
	"it helpdesk",
	"helpdesk",
	"it operations",
	"it ops",
	"itops",
	"system administrator",
	"sysadmin",
	"network engineer",
	"network administrator",
	"database administrator",
	"dba",
	"blockchain",
	"web3",
	"game developer",
	"unity",
	"unreal",
	"quantitative researcher",
	"quantitative developer",
	"quant",
	"business analyst",
	"technical writer",
	"release manager",
	"it manager",
	"it specialist",
	"it security",
	"it infrastructure",
	"it audit",
	"it consultant",
	"information technology",
}

var itDepartmentKeywords = []string{
	"engineering",
	"software",
	"technology",
	"tech",
	"data",
	"ai",
	"machine learning",
	"security",
	"infosec",
	"devops",
	"sre",
	"infrastructure",
	"cloud",
	"platform",
	"qa",
	"quality",
	"product",
	"design",
	"it",
	"information technology",
	"research",
	"quant",
	"r d",
}

// IsITRole returns true when a job's title/department represents an IT/tech role
// and is not excluded by the non-IT/manufacturing blocklist.
func IsITRole(title, department string) bool {
	ft := foldATSText(title)
	fd := foldATSText(department)
	if ft == "" {
		return false
	}
	for _, blocked := range nonITTitleBlocklist {
		if hasToken(ft, blocked) {
			return false
		}
	}
	for _, blocked := range nonITGenericTitles {
		if hasToken(ft, blocked) {
			return false
		}
	}
	if hasToken(fd, "talent community") || hasToken(fd, "bilingual career opportunities") {
		return false
	}
	if fd != "" {
		for _, blockedDept := range nonITDepartmentBlocklist {
			if hasToken(fd, blockedDept) {
				// Only allow unambiguous software/IT titles inside non-IT departments.
				for _, sw := range strongSoftwareTitleKeywords {
					if hasToken(ft, sw) {
						return true
					}
				}
				return false
			}
		}
	}
	for _, kw := range itRoleKeywords {
		if hasToken(ft, kw) {
			return true
		}
	}
	if fd != "" {
		for _, kw := range itDepartmentKeywords {
			if hasToken(fd, kw) {
				return true
			}
		}
	}
	return false
}

// ParseBoardList parses a comma-separated ATS board slug override string, returning a
// deduplicated slice of non-empty trimmed slugs or a copy of defaults when raw is empty.
func ParseBoardList(raw string, defaults []string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		slug := strings.TrimSpace(part)
		if slug == "" {
			continue
		}
		if _, dup := seen[slug]; dup {
			continue
		}
		seen[slug] = struct{}{}
		out = append(out, slug)
	}
	if len(out) > 0 {
		return out
	}
	if len(defaults) == 0 {
		return nil
	}
	cp := make([]string, len(defaults))
	copy(cp, defaults)
	return cp
}

// TruncateRunes truncates s to at most max Unicode runes without splitting multi-byte characters.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
