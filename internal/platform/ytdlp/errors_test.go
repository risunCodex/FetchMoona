package ytdlp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"fetchmoona/internal/extract"
)

func kindOf(err error) extract.ErrorKind {
	var ee *extract.ExtractError
	if errors.As(err, &ee) {
		return ee.Kind
	}
	return ""
}

func TestClassifyError_Timeout(t *testing.T) {
	err := classifyError(context.Background(), errors.New("timed out"), "ERROR: timed out")
	assert.Equal(t, extract.KindTimeout, kindOf(err))
}

func TestClassifyError_ContextDeadlineExceeded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	<-ctx.Done()

	err := classifyError(ctx, errors.New("read error"), "some stderr")
	assert.Equal(t, extract.KindTimeout, kindOf(err))
}

func TestClassifyError_ContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := classifyError(ctx, errors.New("signal: killed"), "")
	assert.Equal(t, context.Canceled, err)
}

func TestClassifyError_AuthRequired_SignIn(t *testing.T) {
	stderr := "ERROR: Sign in to confirm you are not a bot"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindAuthRequired, kindOf(err))
}

func TestClassifyError_AuthRequired_LoginRequired(t *testing.T) {
	stderr := "ERROR: Login required to access this video"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindAuthRequired, kindOf(err))
}

func TestClassifyError_AuthRequired_PrivateVideo(t *testing.T) {
	stderr := "ERROR: This video is private"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindAuthRequired, kindOf(err))
}

func TestClassifyError_AuthRequired_MembersOnly(t *testing.T) {
	stderr := "ERROR: Join this channel to access members-only content"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindAuthRequired, kindOf(err))
}

func TestClassifyError_AuthRequired_AgeRestricted(t *testing.T) {
	stderr := "ERROR: Sign in to confirm your age"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindAuthRequired, kindOf(err))
}

func TestClassifyError_UnsupportedURL(t *testing.T) {
	stderr := "ERROR: Unsupported URL"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindUnsupported, kindOf(err))
}

func TestClassifyError_NoExtractor(t *testing.T) {
	stderr := "ERROR: No suitable extractor found"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindUnsupported, kindOf(err))
}

func TestClassifyError_Upstream_HTTP429(t *testing.T) {
	stderr := "ERROR: Unable to download webpage: HTTP Error 429"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindUpstream, kindOf(err))
}

func TestClassifyError_Upstream_HTTP500(t *testing.T) {
	stderr := "ERROR: HTTP Error 500"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindUpstream, kindOf(err))
}

func TestClassifyError_Upstream_HTTP503(t *testing.T) {
	stderr := "ERROR: HTTP Error 503: Service Unavailable"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindUpstream, kindOf(err))
}

func TestClassifyError_Upstream_ConnectionRefused(t *testing.T) {
	stderr := "ERROR: Unable to download webpage: Connection refused"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindUpstream, kindOf(err))
}

func TestClassifyError_Upstream_DNS(t *testing.T) {
	stderr := "ERROR: Name or service not known"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindUpstream, kindOf(err))
}

func TestClassifyError_Generic(t *testing.T) {
	stderr := "ERROR: Something weird happened"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindUpstream, kindOf(err))
}

func TestClassifyError_EmptyStderr(t *testing.T) {
	err := classifyError(context.Background(), errors.New("exit 1"), "")
	assert.Error(t, err)
	assert.Equal(t, extract.KindUpstream, kindOf(err))
}

func TestClassifyError_CaseInsensitive(t *testing.T) {
	stderr := "error: PRIVATE VIDEO not available"
	err := classifyError(context.Background(), errors.New("exit 1"), stderr)
	assert.Equal(t, extract.KindAuthRequired, kindOf(err))
}

// --- truncateStderr ---

func TestTruncateStderr_FirstLine(t *testing.T) {
	stderr := "ERROR: first line\nWARNING: ignore\nERROR: second line"
	result := truncateStderr(stderr)
	assert.Equal(t, "ERROR: first line", result)
}

func TestTruncateStderr_SkipsWarning(t *testing.T) {
	stderr := "WARNING: something\nERROR: actual error"
	result := truncateStderr(stderr)
	assert.Equal(t, "ERROR: actual error", result)
}

func TestTruncateStderr_CapsAt200(t *testing.T) {
	stderr := "ERROR: " + strings.Repeat("x", 300)
	result := truncateStderr(stderr)
	assert.Len(t, result, 200)
}

func TestTruncateStderr_Empty(t *testing.T) {
	result := truncateStderr("")
	assert.Empty(t, result)
}

func TestTruncateStderr_WhitespaceOnly(t *testing.T) {
	result := truncateStderr("   \n\n  ")
	assert.Empty(t, result)
}
