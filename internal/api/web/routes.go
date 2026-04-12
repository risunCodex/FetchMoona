package web

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"fetchmoona/internal/api"
	"fetchmoona/internal/auth"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
)

type Router struct {
	extractSvc  api.ExtractService
	downloadSvc api.DownloadService
	mergeSvc    api.MergeService
	jobManager  api.JobService
	jwtAuth     *auth.JWTAuthenticator
	logger      *slog.Logger
	mux         *http.ServeMux
}

func NewRouter(
	extractSvc api.ExtractService,
	downloadSvc api.DownloadService,
	mergeSvc api.MergeService,
	jobManager api.JobService,
	jwtAuth *auth.JWTAuthenticator,
	logger *slog.Logger,
) *Router {
	r := &Router{
		extractSvc:  extractSvc,
		downloadSvc: downloadSvc,
		mergeSvc:    mergeSvc,
		jobManager:  jobManager,
		jwtAuth:     jwtAuth,
		logger:      logger,
		mux:         http.NewServeMux(),
	}
	r.routes()
	return r
}

func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mux.ServeHTTP(w, req)
}

func (r *Router) routes() {
	r.mux.HandleFunc("POST /api/web/session", r.handleSession)
	r.mux.HandleFunc("POST /api/web/extract", r.handleExtract)
	r.mux.HandleFunc("POST /api/web/download", r.handleDownload)
	r.mux.HandleFunc("POST /api/web/merge", r.handleMerge)
	r.mux.HandleFunc("GET /api/web/jobs/{id}", r.handleJobStatus)
	r.mux.HandleFunc("GET /api/web/jobs/{id}/artifact", r.handleJobArtifact)
	r.mux.HandleFunc("GET /api/web/stats", r.handleStats)
	r.mux.HandleFunc("POST /api/web/stats/log", r.handleStatsLog)
	r.mux.HandleFunc("/api/web/stats", r.handleStats)
	r.mux.HandleFunc("/api/web/stats/log", r.handleStatsLog)
}

type sessionRequest struct {
	ClientID string `json:"client_id"`
}

type extractRequest struct {
	URL  string `json:"url"`
	Auth struct {
		Cookie string `json:"cookie,omitempty"`
	} `json:"auth,omitempty"`
}

type downloadRequest struct {
	URL      string `json:"url"`
	Filename string `json:"filename,omitempty"`
	Platform string `json:"platform,omitempty"`
	Auth     struct {
		Cookie string `json:"cookie,omitempty"`
	} `json:"auth,omitempty"`
}

type mergeRequest struct {
	VideoURL string `json:"video_url"`
	AudioURL string `json:"audio_url"`
	Filename string `json:"filename,omitempty"`
	Auth     struct {
		Cookie string `json:"cookie,omitempty"`
	} `json:"auth,omitempty"`
}

func (r *Router) handleSession(w http.ResponseWriter, req *http.Request) {
	start := time.Now()
	if expected := strings.TrimSpace(os.Getenv("WEB_BOOTSTRAP_SECRET")); expected != "" {
		if strings.TrimSpace(req.Header.Get("X-Web-Key")) != expected {
			api.WriteError(w, http.StatusUnauthorized, "invalid web bootstrap key", start)
			return
		}
	}

	var body sessionRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		api.WriteError(w, http.StatusBadRequest, "invalid request body", start)
		return
	}

	token, expiresIn, err := r.jwtAuth.CreateToken(body.ClientID)
	if err != nil {
		api.WriteError(w, http.StatusBadRequest, err.Error(), start)
		return
	}

	api.WriteSuccess(w, map[string]interface{}{
		"token":      token,
		"expires_in": expiresIn,
	}, start)
}

func (r *Router) handleExtract(w http.ResponseWriter, req *http.Request) {
	start := time.Now()

	var body extractRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		api.WriteError(w, http.StatusBadRequest, "invalid request body", start)
		return
	}

	opts := extract.ExtractOptions{
		UseAuth:      body.Auth.Cookie != "",
		CookieHeader: body.Auth.Cookie,
	}

	result, err := r.extractSvc.Extract(context.Background(), body.URL, opts)
	if err != nil {
		api.WriteExtractError(w, err, start)
		return
	}
	stats.record(statsEventExtraction, 1)

	api.WriteSuccess(w, result, start)
}

func (r *Router) handleDownload(w http.ResponseWriter, req *http.Request) {
	start := time.Now()

	var body downloadRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		api.WriteError(w, http.StatusBadRequest, "invalid request body", start)
		return
	}

	downloadReq := media.DownloadRequest{
		URL:          body.URL,
		Filename:     body.Filename,
		Platform:     body.Platform,
		CookieHeader: body.Auth.Cookie,
	}

	result, err := r.downloadSvc.Download(context.Background(), downloadReq)
	if err != nil {
		api.WriteExtractError(w, err, start)
		return
	}
	stats.record(statsEventDownload, 1)

	http.ServeFile(w, req, result.FilePath)
}

func (r *Router) handleMerge(w http.ResponseWriter, req *http.Request) {
	start := time.Now()

	var body mergeRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		api.WriteError(w, http.StatusBadRequest, "invalid request body", start)
		return
	}

	mergeReq := media.MergeRequest{
		VideoURL:     body.VideoURL,
		AudioURL:     body.AudioURL,
		Filename:     body.Filename,
		CookieHeader: body.Auth.Cookie,
	}

	result, err := r.mergeSvc.Merge(context.Background(), mergeReq)
	if err != nil {
		api.WriteExtractError(w, err, start)
		return
	}

	http.ServeFile(w, req, result.FilePath)
}

func (r *Router) handleJobStatus(w http.ResponseWriter, req *http.Request) {
	start := time.Now()
	jobID := req.PathValue("id")

	job, err := r.jobManager.Get(jobID)
	if err != nil {
		api.WriteError(w, http.StatusNotFound, "job not found", start)
		return
	}

	api.WriteSuccess(w, job, start)
}

func (r *Router) handleJobArtifact(w http.ResponseWriter, req *http.Request) {
	start := time.Now()
	jobID := req.PathValue("id")

	job, artifact, err := r.jobManager.Artifact(jobID)
	if err != nil {
		api.WriteError(w, http.StatusNotFound, "artifact not found", start)
		return
	}

	if job.State != "completed" {
		api.WriteError(w, http.StatusNotFound, "job not completed", start)
		return
	}
	stats.record(statsEventDownload, 1)

	http.ServeFile(w, req, artifact.Path)
}
