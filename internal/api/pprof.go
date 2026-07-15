package api

import (
	"log/slog"
	"net/http"
	"net/http/pprof"
	"os"
)

// registerPprof registers pprof profiling endpoints on the given mux.
// Endpoints are only registered when the DEBUG environment variable is set to "1",
// keeping profiling disabled in production by default.
//
// Registered endpoints:
//   - /debug/pprof/          - index page with links to all profiles
//   - /debug/pprof/cmdline   - running program's command line
//   - /debug/pprof/profile   - CPU profile (30s by default, ?seconds=N)
//   - /debug/pprof/symbol    - symbol lookup
//   - /debug/pprof/trace     - execution trace (?seconds=N)
//   - /debug/pprof/heap      - heap memory allocations (via Index handler)
//   - /debug/pprof/goroutine - goroutine stack traces (via Index handler)
//   - /debug/pprof/block     - blocking profile (via Index handler)
//   - /debug/pprof/mutex     - mutex contention profile (via Index handler)
//   - /debug/pprof/allocs    - memory allocations (via Index handler)
func registerPprof(mux *http.ServeMux, log *slog.Logger) {
	if os.Getenv("DEBUG") != "1" {
		return
	}
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	log.Info("pprof profiling endpoints enabled at /debug/pprof/")
}
