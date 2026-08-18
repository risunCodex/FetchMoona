package downloader

import (
	"errors"
	"testing"

	"fetchmoona/internal/downloader/engine"
)

func TestPrincipalFingerprintDeterministicAndDistinct(t *testing.T) {
	webAccount := Principal{Channel: "web", AccountID: "11111111-1111-1111-1111-111111111111"}
	apiAccount := Principal{Channel: "api", AccountID: "11111111-1111-1111-1111-111111111111"}
	webGuest := Principal{Channel: "web", AccountID: ""}

	// Same principal → same fingerprint.
	if a, b := PrincipalFingerprint(webAccount), PrincipalFingerprint(webAccount); a != b {
		t.Fatalf("fingerprint not deterministic: %q != %q", a, b)
	}

	// Channel is part of the identity: same account on different channels differs.
	if a, b := PrincipalFingerprint(webAccount), PrincipalFingerprint(apiAccount); a == b {
		t.Fatal("same account on different channels must have distinct fingerprints")
	}

	// Guests share the channel class; they must differ from an authenticated user.
	if a, b := PrincipalFingerprint(webGuest), PrincipalFingerprint(webAccount); a == b {
		t.Fatal("guest and authenticated fingerprint must differ")
	}
	// Two guests on same channel share one bounded ownership class.
	if a, b := PrincipalFingerprint(Principal{Channel: "web"}), PrincipalFingerprint(Principal{Channel: "web", ClientIP: "1.2.3.4"}); a != b {
		t.Fatal("guest fingerprint must not include client IP (privacy)")
	}
}

func TestAuthorizeTaskAllowsOwner(t *testing.T) {
	owner := Principal{Channel: "web", AccountID: "11111111-1111-1111-1111-111111111111"}
	task := engine.Task{ID: "task-1", Owner: PrincipalFingerprint(owner)}
	svc, err := NewService(ServiceConfig{Registry: NewRegistry(0)})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	if err := svc.AuthorizeTask(owner, task); err != nil {
		t.Fatalf("AuthorizeTask() error = %v, want nil", err)
	}
}

func TestAuthorizeTaskRejectsWrongOwner(t *testing.T) {
	owner := Principal{Channel: "web", AccountID: "11111111-1111-1111-1111-111111111111"}
	other := Principal{Channel: "web", AccountID: "22222222-2222-2222-2222-222222222222"}
	task := engine.Task{ID: "task-1", Owner: PrincipalFingerprint(owner)}
	svc, _ := NewService(ServiceConfig{Registry: NewRegistry(0)})
	if err := svc.AuthorizeTask(other, task); !errors.Is(err, ErrTaskForbidden) {
		t.Fatalf("AuthorizeTask() error = %v, want ErrTaskForbidden", err)
	}
}

func TestAuthorizeTaskRejectsCrossChannel(t *testing.T) {
	owner := Principal{Channel: "web", AccountID: "11111111-1111-1111-1111-111111111111"}
	apiSameAccount := Principal{Channel: "api", AccountID: "11111111-1111-1111-1111-111111111111"}
	task := engine.Task{ID: "task-1", Owner: PrincipalFingerprint(owner)}
	svc, _ := NewService(ServiceConfig{Registry: NewRegistry(0)})
	if err := svc.AuthorizeTask(apiSameAccount, task); !errors.Is(err, ErrTaskForbidden) {
		t.Fatalf("AuthorizeTask() error = %v, want ErrTaskForbidden", err)
	}
}

func TestAuthorizeTaskRejectsLegacyEmptyOwner(t *testing.T) {
	task := engine.Task{ID: "task-1", Owner: ""}
	svc, _ := NewService(ServiceConfig{Registry: NewRegistry(0)})
	if err := svc.AuthorizeTask(Principal{Channel: "web"}, task); !errors.Is(err, ErrTaskForbidden) {
		t.Fatalf("AuthorizeTask() error = %v, want ErrTaskForbidden for legacy task", err)
	}
}
