package main

import (
	_ "embed"
	"net/http"
)

//go:embed ui/index.html
var portalIndexHTML []byte

func (s *Server) handlePortalUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(portalIndexHTML)
}
