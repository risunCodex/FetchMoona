package handlers

import "time"

const (
	workTimeout       = 6 * time.Minute
	extractTimeout    = 30 * time.Second
	prepareTimeout    = 5 * time.Minute
	downloadChoiceTTL = 30 * time.Minute
)
