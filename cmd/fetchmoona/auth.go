package main

import (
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

	return root, mode, nil
}
