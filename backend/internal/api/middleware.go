// Package api provides HTTP middleware for the API.
package api

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
)

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"

// ADMINTokenMiddleware protects admin endpoints with a Bearer token compared
// in constant time. When the token is empty, admin endpoints are disabled (503 fail-closed).
func ADMINTokenMiddleware(next http.Handler, token string, log *slog.Logger) http.Handler {
	enabled := token != ""
	if !enabled && log != nil {
		log.Warn("ADMIN_TOKEN not set; admin endpoints disabled (503 fail-closed)")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !enabled {
			respondJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "admin endpoints disabled", Code: "admin_disabled"})
			return
		}
		provided := ""
		if parts := strings.SplitN(r.Header.Get("Authorization"), " ", 2); len(parts) == 2 && parts[0] == "Bearer" {
			provided = parts[1]
		}
		if subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
			respondJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "unauthorized", Code: "auth_required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// securityHeadersMW attaches hardening response headers to every HTTP response.
func securityHeadersMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// csrfMW enforces same-origin checks on state-changing browser requests while
// allowing non-browser CLI/TUI clients that omit Origin and Sec-Fetch-Site.
func csrfMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
			if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
				respondJSON(w, http.StatusForbidden, ErrorResponse{Error: "forbidden cross-site request", Code: "csrf_rejected"})
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Host != r.Host {
					respondJSON(w, http.StatusForbidden, ErrorResponse{Error: "forbidden cross-origin request", Code: "csrf_rejected"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
