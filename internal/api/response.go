package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
)

// jsonBufPool reuses byte buffers for JSON serialization.
// Avoids per-response allocation from json.NewEncoder's internal buffer.
var jsonBufPool = sync.Pool{
	New: func() interface{} { return new(bytes.Buffer) },
}

// Response is the consistent JSON envelope returned by all endpoints.
type Response struct {
	OK             bool   `json:"ok"`
	Data           any    `json:"data,omitempty"`
	Error          string `json:"error,omitempty"`
	Message        string `json:"message,omitempty"`
	ResponseTimeMs int64  `json:"response_time_ms"`
}

// WriteJSON writes a Response with the given status code using a pooled buffer.
// Marshal → single Write is faster than Encoder.Encode because it avoids the
// extra syscall from streaming writes and enables buffer reuse.
func WriteJSON(w http.ResponseWriter, status int, resp Response) {
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer jsonBufPool.Put(buf)

	if err := json.NewEncoder(buf).Encode(resp); err != nil {
		slog.Warn("api: failed to encode response", "error", err)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

// WriteSuccess writes a 200 OK success response.
func WriteSuccess(w http.ResponseWriter, data any, elapsed int64) {
	WriteJSON(w, http.StatusOK, Response{
		OK:             true,
		Data:           data,
		ResponseTimeMs: elapsed,
	})
}

// WriteError writes an error response with the given status, code, and message.
func WriteError(w http.ResponseWriter, status int, errCode, message string, elapsed int64) {
	WriteErrorData(w, status, errCode, message, nil, elapsed)
}

func WriteErrorData(w http.ResponseWriter, status int, errCode, message string, data any, elapsed int64) {
	WriteJSON(w, status, Response{
		OK:             false,
		Data:           data,
		Error:          errCode,
		Message:        message,
		ResponseTimeMs: elapsed,
	})
}

// respondRawJSON writes pre-marshaled JSON bytes directly to avoid double serialization.
// This is used when data has already been marshaled (e.g., for caching) to avoid
// marshaling twice. The bytes should be the marshaled form of the data field.
func respondRawJSON(r *http.Request, w http.ResponseWriter, status int, data []byte) {
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer jsonBufPool.Put(buf)

	elapsed := elapsedFromCtx(r.Context())

	// Build JSON envelope manually to avoid re-marshaling data
	buf.WriteString(`{"ok":true,"data":`)
	buf.Write(data)
	buf.WriteString(`,"response_time_ms":`)
	buf.WriteString(strconv.FormatInt(elapsed, 10))
	buf.WriteByte('}')

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}
