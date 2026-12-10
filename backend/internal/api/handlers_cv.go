// Package api provides HTTP CV matching handlers (§6.1).
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"job-market-listener/backend/internal/cv"
	"job-market-listener/backend/internal/store"
)

// handleCVMatch POST /api/cv/match
func (a *App) handleCVMatch(w http.ResponseWriter, r *http.Request) {
	// Limit upload to 5 MB (§7.3 security).
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
	if err := r.ParseMultipartForm(5 << 20); err != nil {
		if errors.Is(err, http.ErrMissingFile) || strings.Contains(err.Error(), "too large") {
			respondJSON(w, http.StatusRequestEntityTooLarge, ErrorResponse{Error: "file too large (max 5 MB)", Code: "entity_too_large"})
			return
		}
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid multipart request: " + err.Error(), Code: "bad_request"})
		return
	}

	file, _, err := r.FormFile("cv")
	if err != nil {
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "missing cv file", Code: "missing_file"})
		return
	}
	defer file.Close()

	fileBytes, err := io.ReadAll(file)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to read cv file: " + err.Error(), Code: "read_failed"})
		return
	}

	// Magic-byte validation: %PDF or PK only.
	if !hasValidCVMagic(fileBytes) {
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "unsupported file type (PDF/DOCX required)", Code: "unsupported_file"})
		return
	}

	// Parse filters (JSON) from form field.
	filters := CVMatchFilterDTO{}
	if v := r.FormValue("filters"); v != "" {
		if err := json.Unmarshal([]byte(v), &filters); err != nil {
			respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid filters JSON: " + err.Error(), Code: "bad_request"})
			return
		}
	}
	if filters.PostedWithin != 0 {
		switch filters.PostedWithin {
		case 7, 14, 30:
		default:
			respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "posted_within must be 7, 14 or 30", Code: "invalid_posted_within"})
			return
		}
	}

	// Extract CV text (never stored).
	cvText, err := cv.ParseCV(fileBytes)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: err.Error(), Code: "parse_failed"})
		return
	}

	filter := storeCVMatchFilter(filters)
	var matches []cv.CVMatchResult
	if a.ops != nil && a.ops.matchCV != nil {
		matches, err = a.ops.matchCV(r.Context(), cvText, filter,
			a.Cfg.LLMModelMatch, a.Cfg.EmbeddingModel, a.Cfg.LLMModelExtract)
	} else {
		matches, err = a.CVMatcher.MatchCV(r.Context(), cvText, filter,
			a.Cfg.LLMModelMatch, a.Cfg.EmbeddingModel, a.Cfg.LLMModelExtract)
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "match_failed"})
		return
	}

	items := make([]CVMatchItemDTO, len(matches))
	for i, m := range matches {
		items[i] = CVMatchItemDTO{
			Job:           cvCandidateToSummary(m.Job),
			MatchScore:    m.MatchScore,
			MatchReasons:  m.MatchReasons,
			SkillGaps:     m.SkillGaps,
			CVSuggestions: m.CVSuggestions,
			SourceLinks:   sourceLinksDTO(m.Job.SourceLinks),
		}
	}
	respondJSON(w, http.StatusOK, CVMatchResponse{
		Filters:        filters,
		CandidateCount: len(items),
		Items:          items,
	})
}

func hasValidCVMagic(b []byte) bool {
	return len(b) >= 4 && ((b[0] == '%' && b[1] == 'P' && b[2] == 'D' && b[3] == 'F') ||
		(b[0] == 'P' && b[1] == 'K'))
}

func storeCVMatchFilter(f CVMatchFilterDTO) store.CVMatchFilter {
	return store.CVMatchFilter{
		PostedWithin: f.PostedWithin,
		City:         f.City,
		WorkMode:     f.WorkMode,
		Level:        f.Level,
		Role:         f.Role,
		Source:       f.Source,
		MinSalary:    f.MinSalary,
	}
}
