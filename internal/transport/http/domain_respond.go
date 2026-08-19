package http

import (
	"net/http"
	"strconv"
)

// WriteDomainError writes a DomainError into the standard JSON envelope.
// Internal cause is retained for logging only; the public response is safe.
func WriteDomainError(r *http.Request, w http.ResponseWriter, err error) {
	de := AsDomain(err)
	if de == nil {
		de = NewDomainError(ErrorCodeServiceError, http.StatusInternalServerError, "an internal error occurred", err, 0)
	}
	status := de.HTTPStatus
	if status == 0 {
		status = http.StatusInternalServerError
	}
	if de.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(de.RetryAfter.Seconds())))
	}
	unified := UnifiedFor(de.Code)
	_, message := Resolve(unified)
	WriteErrorData(w, status, string(unified), message, nil, elapsedFromCtx(r.Context()))
}

func respondDomainErr(r *http.Request, w http.ResponseWriter, err error) {
	WriteDomainError(r, w, err)
}
