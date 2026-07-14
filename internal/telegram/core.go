package telegram

import (
	"context"
	"errors"
	"time"
)

var (
	ErrAccountUnavailable = errors.New("telegram: account is unavailable")
	ErrQuotaExceeded      = errors.New("telegram: quota exceeded")
)

// Actor is the authenticated Telegram principal. Account and quota adapters
// must bind all authorization decisions to TelegramUserID, never to chat text.
type Actor struct {
	TelegramUserID int64
	ChatID         int64
	Locale         Locale
}

// Account is the opaque account identity established by the account domain.
type Account struct {
	ID   string
	Plan string
}

// Quota is safe to expose in a chat status response.
type Quota struct {
	Remaining int
	ResetAt   time.Time
}

// AccountQuota binds a Telegram actor to an account and atomically reserves a
// link operation before shared media processing begins. Implementations own
// persistence, idempotency, and distributed concurrency.
type AccountQuota interface {
	ReserveLink(ctx context.Context, actor Actor) (Account, Quota, error)
	Status(ctx context.Context, actor Actor) (Account, Quota, error)
	// LinkIdentity atomically consumes a one-time link code and binds the
	// Telegram actor to the correct active account exactly once.
	LinkIdentity(ctx context.Context, actor Actor, code string) (Account, error)
	// UnlinkIdentity detaches the Telegram actor from the linked account
	// so future work uses the bounded guest policy.
	UnlinkIdentity(ctx context.Context, actor Actor) error
}

// LinkRequest is the typed boundary between Telegram ingress and shared media
// processing. The bot never calls its own HTTP API and never downloads CDN URLs.
type LinkRequest struct {
	Actor Actor
	URL   string
}

// MediaAsset is metadata and an opaque delivery reference returned by shared
// media processing. FallbackReference is never a remote CDN URL.
type MediaAsset struct {
	ID                string
	Filename          string
	ContentType       string
	SizeBytes         int64
	FallbackReference string

	// UploadPath is an internal, resolved regular-file path. It is never
	// serialized or sent to Telegram; direct delivery removes it after use.
	UploadPath string
}

// QualityOption is safe display metadata for one pre-download choice. It
// deliberately contains no source URL or account identity.
type QualityOption struct {
	Label string
}

// LinkResult is produced by the shared media core after it validates and
// processes a submitted link. A non-empty QualityOptions means the caller must
// select once before the adapter starts a download.
type LinkResult struct {
	Title          string
	Assets         []MediaAsset
	QualityOptions []QualityOption
}

// MediaCore is deliberately a typed, injectable shared-core adapter. It is the
// only URL-processing boundary used by Telegram command routing.
type MediaCore interface {
	ProcessTelegramLink(ctx context.Context, account Account, request LinkRequest) (LinkResult, error)
}

// QualitySelectableMediaCore is implemented only when the shared extraction
// output can safely distinguish quality variants from an album.
type QualitySelectableMediaCore interface {
	MediaCore
	ProcessTelegramQuality(ctx context.Context, account Account, request LinkRequest, quality string) (LinkResult, error)
}

// DocumentUpload names a bounded local artifact for Telegram's multipart API.
// Path is transport-internal and must never appear in a Bot API text field.
type DocumentUpload struct {
	Filename    string
	ContentType string
	SizeBytes   int64
	Path        string
}

// CallbackButton is an opaque inline callback. CallbackData is a short token,
// never a source URL, CDN URL, credential, or account identifier.
type CallbackButton struct {
	Text         string
	CallbackData string
}

// Messenger is the small Telegram output boundary used by commands. A direct
// Telegram HTTP implementation can satisfy it without a bot framework.
type Messenger interface {
	SendMessage(ctx context.Context, chatID int64, text string) error
	SendDocument(ctx context.Context, chatID int64, upload DocumentUpload) error
	SendFallbackButton(ctx context.Context, chatID int64, text, callbackData string) error
	SendQualityButtons(ctx context.Context, chatID int64, text string, buttons []CallbackButton) error
	AnswerCallback(ctx context.Context, callbackID, text string) error
}
