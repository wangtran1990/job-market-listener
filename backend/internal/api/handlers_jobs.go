// Package api provides HTTP job handlers (§6.1).
package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"job-market-listener/backend/internal/store"
)

// handleJobsList GET /api/jobs
func (a *App) handleJobsList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.JobFilter{
		Query:    q.Get("q"),
		City:     q.Get("city"),
		Role:     q.Get("role"),
		Level:    q.Get("level"),
		WorkMode: q.Get("work_mode"),
		Source:   q.Get("source"),
		Skill:    q.Get("skill"),
		Sort:     q.Get("sort"),
		Page:     1,
		PageSize: 20,
	}
	salParam := q.Get("min_salary")
	if salParam == "" {
		salParam = q.Get("salary_min")
	}
	if salParam != "" {
		if n, err := strconv.ParseInt(salParam, 10, 64); err == nil {
			f.SalaryMinVND = &n
		}
	}
	if v := q.Get("posted_within"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			f.PostedWithinDays = n
		}
	}
	if v := q.Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			f.Page = n
		}
	}
	if v := q.Get("page_size"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100 {
			f.PageSize = n
		}
	}

	var (
		items []store.CanonicalJob
		total int64
		err   error
	)
	if a.ops != nil && a.ops.listJobs != nil {
		items, total, err = a.ops.listJobs(r.Context(), f)
	} else {
		items, total, err = a.Store.ListJobs(r.Context(), f)
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "list_failed"})
		return
	}
	out := make([]JobSummaryDTO, len(items))
	for i, it := range items {
		out[i] = jobSummaryDTO(it)
	}
	respondJSON(w, http.StatusOK, JobsListResponse{Items: out, Total: total, Page: f.Page, PageSize: f.PageSize})
}

// handleJobDetail GET /api/jobs/{id}
func (a *App) handleJobDetail(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid job id", Code: "invalid_id"})
		return
	}

	var (
		c     store.CanonicalJob
		links []store.SourceLink
	)
	if a.ops != nil && a.ops.getJobDetail != nil {
		c, links, err = a.ops.getJobDetail(r.Context(), id)
	} else {
		c, links, err = a.Store.GetJobDetail(r.Context(), id)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "no rows") {
			respondJSON(w, http.StatusNotFound, ErrorResponse{Error: "job not found", Code: "not_found"})
			return
		}
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "detail_failed"})
		return
	}
	dto := JobDetailDTO{
		JobSummaryDTO:  jobSummaryDTO(c),
		SalaryMin:      c.SalaryMin,
		SalaryMax:      c.SalaryMax,
		SalaryCurrency: c.SalaryCurrency,
		District:       c.District,
		ExpYearsMin:    c.ExpYearsMin,
		ExpYearsMax:    c.ExpYearsMax,
		LanguageReq:    c.LanguageReq,
		Domain:         c.Domain,
		Summary:        c.Summary,
		FirstSeenAt:    c.FirstSeenAt,
		SourceLinks:    sourceLinksDTO(links),
	}
	respondJSON(w, http.StatusOK, dto)
}

// handleFacets GET /api/facets
func (a *App) handleFacets(w http.ResponseWriter, r *http.Request) {
	var (
		f   store.Facets
		err error
	)
	if a.ops != nil && a.ops.getFacets != nil {
		f, err = a.ops.getFacets(r.Context())
	} else {
		f, err = a.Store.GetFacets(r.Context())
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "facets_failed"})
		return
	}
	respondJSON(w, http.StatusOK, FacetsResponse{
		Cities:    f.Cities,
		Roles:     f.Roles,
		Levels:    f.Levels,
		Sources:   f.Sources,
		WorkModes: f.WorkModes,
		Skills:    f.Skills,
	})
}

func jobSummaryDTO(c store.CanonicalJob) JobSummaryDTO {
	return JobSummaryDTO{
		ID:               c.ID,
		Title:            c.Title,
		Company:          c.CompanyRaw,
		Role:             c.Role,
		Level:            c.Level,
		Skills:           c.Skills,
		SalaryMinVND:     c.SalaryMinVND,
		SalaryMaxVND:     c.SalaryMaxVND,
		SalaryNegotiable: c.SalaryNegotiable,
		City:             c.City,
		WorkMode:         c.WorkMode,
		Sources:          c.Sources,
		PostedAt:         c.PostedAt,
		LastSeenAt:       c.LastSeenAt,
	}
}

func cvCandidateToSummary(c store.CVMatchCandidate) JobSummaryDTO {
	return JobSummaryDTO{
		ID:           c.ID,
		Title:        c.Title,
		Company:      c.CompanyRaw,
		Role:         c.Role,
		Level:        c.Level,
		Skills:       c.Skills,
		SalaryMinVND: c.SalaryMinVND,
		SalaryMaxVND: c.SalaryMaxVND,
		City:         c.City,
		WorkMode:     c.WorkMode,
		PostedAt:     c.PostedAt,
	}
}

func sourceLinksDTO(links []store.SourceLink) []SourceLinkDTO {
	out := make([]SourceLinkDTO, len(links))
	for i, l := range links {
		out[i] = SourceLinkDTO{Source: l.Source, URL: l.URL}
	}
	return out
}
