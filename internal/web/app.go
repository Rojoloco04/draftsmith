package web

import (
	"encoding/json"
	"net/http"
)

// AppControl lets a newly started copy of the app deal with this one:
// bring its window to the front (same build), or have it quit (another
// build is taking over).
type AppControl struct {
	// Build identifies this exe ("draftsmith 0.3.0 (98af145, ...)").
	Build string
	// Show brings the app window to the front; nil without a window.
	Show func()
	// Quit shuts this copy down.
	Quit func()
}

// SetAppControl turns on /app/info, /app/show and /app/quit.
func (s *Server) SetAppControl(c AppControl) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.app = c
}

// AppHeader must be on /app requests (value "app"): a page on another
// site can't send it without a preflight the server never answers.
const AppHeader = "X-Draftsmith"

func (s *Server) appInfo(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) || r.Header.Get(AppHeader) != "app" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	build, window := s.app.Build, s.app.Show != nil
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"build": build, "window": window})
}

func (s *Server) appAction(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) || r.Header.Get(AppHeader) != "app" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	c := s.app
	s.mu.Unlock()
	var f func()
	switch r.PathValue("action") {
	case "show":
		f = c.Show
	case "quit":
		f = c.Quit
	}
	if f == nil {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	go f()
}
