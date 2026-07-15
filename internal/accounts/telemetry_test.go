package accounts

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedactMetadataExcludesSecretsAndURLs(t *testing.T) {
	t.Parallel()

	metadata := RedactMetadata(map[string]any{
		"platform":      "instagram",
		"Authorization": "Bearer should-not-survive",
		"api_key":       "should-not-survive",
		"source_url":    "https://cdn.example.test/video.mp4?token=secret",
		"nested": map[string]any{
			"cookie": "session=secret",
			"bucket": "small",
		},
		"formats": []any{"mp4", "https://private.example.test/file"},
		"opaque":  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"link":    "DA-01234567-89ABCDEF-01234567-89ABCDEF",
	})

	assert.Equal(t, "instagram", metadata["platform"])
	assert.NotContains(t, metadata, "Authorization")
	assert.NotContains(t, metadata, "api_key")
	assert.NotContains(t, metadata, "source_url")
	assert.Equal(t, map[string]any{"bucket": "small"}, metadata["nested"])
	assert.Equal(t, []any{"mp4"}, metadata["formats"])
	assert.NotContains(t, metadata, "opaque")
	assert.NotContains(t, metadata, "link")
	assert.Equal(t, "operator request", RedactAuditReason("operator request"))
	assert.Equal(t, "[redacted]", RedactAuditReason("DA-01234567-89ABCDEF-01234567-89ABCDEF"))
	assert.Equal(t, "[redacted]", RedactAuditReason("failed credential DA-01234567-89ABCDEF-01234567-89ABCDEF"))
	assert.Equal(t, "[redacted]", RedactAuditReason("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"))
	assert.Equal(t, "[redacted]", RedactAuditReason("key=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"))
	assert.Equal(t, "[redacted]", RedactAuditReason("Authorization=Bearer secret"))
	assert.Equal(t, "signature=MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY=", RedactAuditReason("signature=MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY="))
}

func TestUsageEventRedactsAllCallerControlledTelemetry(t *testing.T) {
	t.Parallel()

	credential := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	event := redactUsageEventTelemetry(UsageEvent{
		RequestID:       credential,
		Route:           "/api/" + credential,
		UserAgentHash:   credential,
		UserAgentFamily: credential,
		Origin:          "https://source.example.test/path?token=secret",
		FetchSite:       "cross-site",
		IPPrefix:        "203.0.113.99",
	}, "test-pepper")
	assert.NotEmpty(t, event.RequestID)
	assert.Contains(t, event.Route, "/api/")
	assert.NotEqual(t, credential, event.UserAgentHash)
	assert.Len(t, event.UserAgentHash, 64)
	assert.Empty(t, event.UserAgentFamily)
	assert.Equal(t, "https://source.example.test", event.Origin)
	assert.Equal(t, "cross-site", event.FetchSite)
	assert.Equal(t, "203.0.113.0/24", event.IPPrefix)
	assert.Equal(t, []string{"invalid_key"}, normalizeRiskFlags([]string{"invalid_key", credential}))
	assert.Equal(t, "/extract", redactRoute("/extract?source=//cdn.example.test/video"))
	assert.Equal(t, "/extract", redactRoute("/extract?source=https%3A%2F%2Fcdn.example.test%2Fvideo"))
}

func TestUsageEventRequiresCentralOperationCost(t *testing.T) {
	t.Parallel()

	assert.NoError(t, validateUsageEvent(UsageEvent{
		Channel: ChannelWeb, Operation: "extract", Cost: 1, Outcome: UsageAllowed,
	}))
	assert.ErrorIs(t, validateUsageEvent(UsageEvent{
		Channel: ChannelWeb, Operation: "extract", Cost: 2, Outcome: UsageAllowed,
	}), ErrInvalidCost)
	assert.NoError(t, validateUsageEvent(UsageEvent{
		Channel: ChannelAPI, Operation: "extract", Cost: 0, Outcome: UsageDenied,
	}))
}

func TestNormalizeTelemetryPersistsOnlyPrefixAndPepperedHash(t *testing.T) {
	t.Parallel()

	address := netip.MustParseAddr("203.0.113.99")
	telemetry := NormalizeTelemetry(address, "Mozilla/5.0 Chrome/120.0", "HTTPS://Example.Test:443/path", "same-origin", "pepper-a")
	require.Equal(t, "203.0.113.0/24", telemetry.IPPrefix)
	assert.Equal(t, "mozilla/5.0 chrome/120.0", telemetry.UserAgentFamily)
	assert.Len(t, telemetry.UserAgentHash, 64)
	assert.Equal(t, "https://example.test:443", telemetry.Origin)
	assert.Equal(t, "same-origin", telemetry.FetchSite)

	otherPepper := NormalizeTelemetry(address, "Mozilla/5.0 Chrome/120.0", "", "invalid", "pepper-b")
	assert.NotEqual(t, telemetry.UserAgentHash, otherPepper.UserAgentHash)
	assert.Empty(t, otherPepper.Origin)
	assert.Empty(t, otherPepper.FetchSite)

	v6 := NormalizeTelemetry(netip.MustParseAddr("2001:db8:1:2:3::1"), "", "", "", "")
	assert.Equal(t, "2001:db8:1::/56", v6.IPPrefix)
}
