package http

// Code-generated from shared/error-codes.json — DO NOT EDIT MANUALLY.
// Run: go generate ./internal/transport/http

import "net/http"

// UnifiedCode is a unified machine-readable error identifier shared between
// FetchMoona-go and DownAria-nx.
type UnifiedCode string

const (
	ErrBadRequest           UnifiedCode = "ERR_BAD_REQUEST"
	ErrUnknownField         UnifiedCode = "ERR_UNKNOWN_FIELD"
	ErrInvalidField         UnifiedCode = "ERR_INVALID_FIELD"
	ErrInvalidIDFormat      UnifiedCode = "ERR_INVALID_ID_FORMAT"
	ErrBodyRequired         UnifiedCode = "ERR_BODY_REQUIRED"
	ErrJSONObjectExpected   UnifiedCode = "ERR_JSON_OBJECT_EXPECTED"
	ErrInvalidURL           UnifiedCode = "ERR_INVALID_URL"
	ErrInvalidEmail         UnifiedCode = "ERR_INVALID_EMAIL"
	ErrInvalidUsername      UnifiedCode = "ERR_INVALID_USERNAME"
	ErrPasswordTooShort     UnifiedCode = "ERR_PASSWORD_TOO_SHORT"
	ErrPasswordTooLong      UnifiedCode = "ERR_PASSWORD_TOO_LONG"
	ErrDuplicateEmail       UnifiedCode = "ERR_DUPLICATE_EMAIL"
	ErrDuplicateUsername    UnifiedCode = "ERR_DUPLICATE_USERNAME"
	ErrUnauthorized         UnifiedCode = "ERR_UNAUTHORIZED"
	ErrInvalidCredentials   UnifiedCode = "ERR_INVALID_CREDENTIALS"
	ErrInvalidAPIKey        UnifiedCode = "ERR_INVALID_API_KEY"
	ErrForbidden            UnifiedCode = "ERR_FORBIDDEN"
	ErrAdminRequired        UnifiedCode = "ERR_ADMIN_REQUIRED"
	ErrOperatorRequired     UnifiedCode = "ERR_OPERATOR_REQUIRED"
	ErrRegistrationDisabled UnifiedCode = "ERR_REGISTRATION_DISABLED"
	ErrUserSuspended        UnifiedCode = "ERR_USER_SUSPENDED"
	ErrUserBanned           UnifiedCode = "ERR_USER_BANNED"
	ErrNotFound             UnifiedCode = "ERR_NOT_FOUND"
	ErrUserNotFound         UnifiedCode = "ERR_USER_NOT_FOUND"
	ErrTaskNotFound         UnifiedCode = "ERR_TASK_NOT_FOUND"
	ErrPageNotFound         UnifiedCode = "ERR_PAGE_NOT_FOUND"
	ErrQuotaExhausted       UnifiedCode = "ERR_QUOTA_EXHAUSTED"
	ErrRateLimited          UnifiedCode = "ERR_RATE_LIMITED"
	ErrFileTooLarge         UnifiedCode = "ERR_FILE_TOO_LARGE"
	ErrDiskPressure         UnifiedCode = "ERR_DISK_PRESSURE"
	ErrEngineShuttingDown   UnifiedCode = "ERR_ENGINE_SHUTTING_DOWN"
	ErrExtractionFailed     UnifiedCode = "ERR_EXTRACTION_FAILED"
	ErrNoFormats            UnifiedCode = "ERR_NO_FORMATS"
	ErrProviderUnavailable  UnifiedCode = "ERR_PROVIDER_UNAVAILABLE"
	ErrGuestVerification    UnifiedCode = "ERR_GUEST_VERIFICATION"
	ErrTurnstileFailed      UnifiedCode = "ERR_TURNSTILE_FAILED"
	ErrRecentAuthRequired   UnifiedCode = "ERR_RECENT_AUTH_REQUIRED"
	ErrHMACInvalid          UnifiedCode = "ERR_HMAC_INVALID"
	ErrIdempotencyConflict  UnifiedCode = "ERR_IDEMPOTENCY_CONFLICT"
	ErrServiceUnavailable   UnifiedCode = "ERR_SERVICE_UNAVAILABLE"
	ErrInternal             UnifiedCode = "ERR_INTERNAL"
	ErrConsoleUnavailable   UnifiedCode = "ERR_CONSOLE_UNAVAILABLE"
)

// ErrorEntry maps an ErrorCode to its HTTP status and user-facing messages.
type ErrorEntry struct {
	Status  int
	Message string // Indonesian (primary)
}

// errorRegistry is the single source of truth for status + message per code.
var errorRegistry = map[UnifiedCode]ErrorEntry{
	ErrBadRequest:           {http.StatusBadRequest, "Permintaan tidak valid"},
	ErrUnknownField:         {http.StatusBadRequest, "Field tidak dikenal"},
	ErrInvalidField:         {http.StatusBadRequest, "Field tidak valid"},
	ErrInvalidIDFormat:      {http.StatusBadRequest, "Format ID tidak valid"},
	ErrBodyRequired:         {http.StatusBadRequest, "Body request wajib diisi"},
	ErrJSONObjectExpected:   {http.StatusBadRequest, "Body harus berupa JSON object"},
	ErrInvalidURL:           {http.StatusBadRequest, "URL tidak valid atau tidak didukung"},
	ErrInvalidEmail:         {http.StatusBadRequest, "Format email tidak valid"},
	ErrInvalidUsername:      {http.StatusBadRequest, "Username tidak valid (3-32 karakter, huruf/angka/dash)"},
	ErrPasswordTooShort:     {http.StatusBadRequest, "Password minimal 8 karakter"},
	ErrPasswordTooLong:      {http.StatusBadRequest, "Password maksimal 128 karakter"},
	ErrDuplicateEmail:       {http.StatusConflict, "Email sudah terdaftar"},
	ErrDuplicateUsername:    {http.StatusConflict, "Username sudah dipakai"},
	ErrUnauthorized:         {http.StatusUnauthorized, "Autentikasi diperlukan"},
	ErrInvalidCredentials:   {http.StatusUnauthorized, "Email atau password salah"},
	ErrInvalidAPIKey:        {http.StatusUnauthorized, "API key tidak valid atau sudah dicabut"},
	ErrForbidden:            {http.StatusForbidden, "Akses ditolak"},
	ErrAdminRequired:        {http.StatusForbidden, "Akses administrator diperlukan"},
	ErrOperatorRequired:     {http.StatusForbidden, "Hanya operator yang bisa mengakses"},
	ErrRegistrationDisabled: {http.StatusForbidden, "Registrasi sedang ditutup"},
	ErrUserSuspended:        {http.StatusForbidden, "Akun Anda sedang ditangguhkan"},
	ErrUserBanned:           {http.StatusForbidden, "Akun Anda telah diblokir"},
	ErrNotFound:             {http.StatusNotFound, "Data tidak ditemukan"},
	ErrUserNotFound:         {http.StatusNotFound, "Pengguna tidak ditemukan"},
	ErrTaskNotFound:         {http.StatusNotFound, "Tugas tidak ditemukan"},
	ErrPageNotFound:         {http.StatusNotFound, "Halaman tidak ditemukan"},
	ErrQuotaExhausted:       {http.StatusTooManyRequests, "Kuota harian Anda sudah habis. Login untuk kuota lebih besar."},
	ErrRateLimited:          {http.StatusTooManyRequests, "Terlalu banyak permintaan, coba lagi nanti"},
	ErrFileTooLarge:         {http.StatusRequestEntityTooLarge, "Ukuran file melebihi batas"},
	ErrDiskPressure:         {http.StatusInsufficientStorage, "Server kehabisan ruang disk"},
	ErrEngineShuttingDown:   {http.StatusServiceUnavailable, "Server sedang restart, coba beberapa saat lagi"},
	ErrExtractionFailed:     {http.StatusBadGateway, "Gagal mengambil data dari platform"},
	ErrNoFormats:            {http.StatusUnprocessableEntity, "Tidak ada format media yang tersedia"},
	ErrProviderUnavailable:  {http.StatusBadGateway, "Platform sedang tidak tersedia"},
	ErrGuestVerification:    {http.StatusUnauthorized, "Verifikasi keamanan diperlukan"},
	ErrTurnstileFailed:      {http.StatusUnauthorized, "Verifikasi Turnstile gagal"},
	ErrRecentAuthRequired:   {http.StatusUnauthorized, "Silakan login ulang untuk aksi ini"},
	ErrHMACInvalid:          {http.StatusUnauthorized, "Signature tidak valid"},
	ErrIdempotencyConflict:  {http.StatusConflict, "Request sudah diproses sebelumnya"},
	ErrServiceUnavailable:   {http.StatusServiceUnavailable, "Layanan sedang tidak tersedia"},
	ErrInternal:             {http.StatusInternalServerError, "Terjadi kesalahan internal"},
	ErrConsoleUnavailable:   {http.StatusServiceUnavailable, "Console belum tersedia"},
}

// Resolve returns the HTTP status and Indonesian message for an error code.
// Falls back to 500 / "Internal server error" for unknown codes.
func Resolve(code UnifiedCode) (int, string) {
	if entry, ok := errorRegistry[code]; ok {
		return entry.Status, entry.Message
	}
	return http.StatusInternalServerError, "Terjadi kesalahan internal"
}

// UnifiedFor maps an internal ErrorCode to its unified public code.
// This is the bridge between the internal classification codes and the
// user-facing ERR_* codes shared with the frontend.
func UnifiedFor(code ErrorCode) UnifiedCode {
	switch code {
	case ErrorCodeInvalidRequest, ErrorCodeInvalidJSON, ErrorCodeInvalidField,
		ErrorCodeUnknownField, ErrorCodeMultipleValues, ErrorCodeTrailingData,
		ErrorCodeInvalidContentType, ErrorCodeRequestBodyTooLarge:
		return ErrBadRequest
	case ErrorCodeUnauthorized:
		return ErrUnauthorized
	case ErrorCodeForbidden:
		return ErrForbidden
	case ErrorCodeNotFound:
		return ErrNotFound
	case ErrorCodeConflict:
		return ErrIdempotencyConflict
	case ErrorCodeRateLimited:
		return ErrRateLimited
	case ErrorCodeQuotaExhausted:
		return ErrQuotaExhausted
	case ErrorCodeCapacityExhausted:
		return ErrServiceUnavailable
	case ErrorCodeInsufficientDisk:
		return ErrDiskPressure
	case ErrorCodeProviderTimeout, ErrorCodeProviderUpstream:
		return ErrProviderUnavailable
	case ErrorCodeDependencyUnavailable:
		return ErrServiceUnavailable
	case ErrorCodeServiceError:
		return ErrInternal
	case ErrorCodeRecentAuthRequired:
		return ErrRecentAuthRequired
	case ErrorCodeSessionRevoked, ErrorCodeSessionInvalid:
		return ErrUnauthorized
	case ErrorCodeIdempotencyConflict:
		return ErrIdempotencyConflict
	case ErrorCodeTaskTerminal:
		return ErrBadRequest
	default:
		return ErrInternal
	}
}
