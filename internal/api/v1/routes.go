package v1

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"fetchmoona/internal/api"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
)

type Router struct {
	extractSvc  api.ExtractService
	downloadSvc api.DownloadService
	mergeSvc    api.MergeService
	jobManager  api.JobService
	logger      *slog.Logger
	mux         *http.ServeMux
}

func NewRouter(
	extractSvc api.ExtractService,
	downloadSvc api.DownloadService,
	mergeSvc api.MergeService,
	jobManager api.JobService,
	logger *slog.Logger,
) *Router {
	r := &Router{
		extractSvc:  extractSvc,
		downloadSvc: downloadSvc,
		mergeSvc:    mergeSvc,
		jobManager:  jobManager,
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
	r.mux.HandleFunc("POST /api/v1/extract", r.handleExtract)
	r.mux.HandleFunc("POST /api/v1/download", r.handleDownload)
	r.mux.HandleFunc("POST /api/v1/merge", r.handleMerge)
	r.mux.HandleFunc("GET /api/v1/jobs/{id}", r.handleJobStatus)
	r.mux.HandleFunc("GET /api/v1/jobs/{id}/artifact", r.handleJobArtifact)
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
	
	http.ServeFile(w, req, artifact.Path)
}
