// Package api provides SPA static serving from the embedded dist directory.
package api

import (
	"embed"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// SPA serves the static frontend dist with index.html fallback for client-side routes.
type SPA struct {
	fs fs.FS
}

func NewSPA() (*SPA, error) {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return nil, err
	}
	return &SPA{fs: sub}, nil
}

func (s *SPA) serveIndex(w http.ResponseWriter, r *http.Request) {
	index, err := s.fs.Open("index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data, err := io.ReadAll(index)
	index.Close()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *SPA) Handler() http.Handler {
	fileServer := http.FileServer(http.FS(s.fs))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" || name == "." || name == "index.html" {
			s.serveIndex(w, r)
			return
		}
		info, err := fs.Stat(s.fs, name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if r.URL.Path == "/favicon.ico" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// SPA fallback: serve index.html so client-side routing works.
			s.serveIndex(w, r)
			return
		case err != nil:
			http.NotFound(w, r)
			return
		case info.IsDir():
			// Reject directory listing; serve index.html for SPA routes.
			s.serveIndex(w, r)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}
