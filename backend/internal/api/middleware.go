// Package api provides HTTP middleware for the API.
package api

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
)

// ADMINTokenMiddleware protects admin endpoints with a Bearer token compared
// in constant time. When the token is empty (dev mode) auth is skipped and a
// startup warning is logged.
func ADMINTokenMiddleware(next http.Handler, token string, log *slog.Logger) http.Handler {
	enabled := token != ""
	if !enabled {
		log.Warn("ADMIN_TOKEN not set; admin endpoints are unprotected (dev mode)")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !enabled {
			http.Error(w, `{"error":"admin disabled"}`, http.StatusServiceUnavailable)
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
