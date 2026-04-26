package main

import (
	"encoding/json"
	"net/http"

	config "fetchmoona/internal/config"
)

type authMode struct {
}

func (m authMode) Enabled() bool {
	return false
}

func setupAuthRoutes(cfg config.Config, baseHandler http.Handler) (http.Handler, authMode, error) {
	mode := authMode{}
	root := http.NewServeMux()
	root.Handle("/", baseHandler)
	root.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	root.Handle("/api/v1/", baseHandler)

	return root, mode, nil
}
