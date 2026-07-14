package accounts

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSafeMetadataPlatformRedactsAndBounds(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		raw  string
		want string
	}{
		"empty":           {raw: ``, want: ""},
		"null":            {raw: `null`, want: ""},
		"object no field": {raw: `{}`, want: ""},
		"plain twitter":   {raw: `{"platform":"twitter"}`, want: "twitter"},
		"uppercase":       {raw: `{"platform":"TikTok"}`, want: "tiktok"},
		"with spaces":     {raw: `{ "platform" : "  youtube " }`, want: "youtube"},
		"non string":      {raw: `{"platform":42}`, want: ""},
		"too long":        {raw: `{"platform":"` + repeat("a", 64) + `"}`, want: ""},
		"special chars":   {raw: `{"platform":"tw!tter"}`, want: ""},
		"credential":      {raw: `{"platform":"Authorization=Bearer secret"}`, want: ""},
		"non object":      {raw: `"twitter"`, want: ""},
		"malformed":       {raw: `{platform:twitter`, want: ""},
	}
	for name, tc := range cases {
		tc := tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, safeMetadataPlatform([]byte(tc.raw)))
		})
	}
}

func TestSanitizeActivitySearchClampsAndEscapes(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", sanitizeActivitySearch(""))
	assert.Equal(t, "", sanitizeActivitySearch("   \t\n"))
	assert.Equal(t, "extract", sanitizeActivitySearch("  EXTRACT "))
	long := repeat("a", 100)
	clamped := sanitizeActivitySearch(long)
	assert.Len(t, clamped, activityMaxSearchLength)
	// LIKE metacharacters must be escaped so a literal search for "100%"
	// does not match every row, and "100_" does not match "1001".
	assert.Equal(t, `100\%`, sanitizeActivitySearch("100%"))
	assert.Equal(t, `abc\_def`, sanitizeActivitySearch("abc_def"))
	assert.Equal(t, `a\\b`, sanitizeActivitySearch(`a\b`))
}

func TestActivityWhereClauseBoundsSearch(t *testing.T) {
	t.Parallel()

	clause, args := activityWhereClause("")
	assert.Equal(t, "", clause)
	assert.Empty(t, args)

	clause, args = activityWhereClause("extract")
	assert.Contains(t, clause, "operation ILIKE $1")
	assert.Contains(t, clause, "route, '')")
	require.Len(t, args, 1)
	assert.Equal(t, "%extract%", args[0])
}

func TestActivityBoundsAreSane(t *testing.T) {
	t.Parallel()

	assert.GreaterOrEqual(t, activityMinPerPage, 1)
	assert.LessOrEqual(t, activityMaxPerPage, 100)
	assert.Greater(t, activityDefaultPerPage, activityMinPerPage)
	assert.LessOrEqual(t, activityDefaultPerPage, activityMaxPerPage)
	assert.LessOrEqual(t, activityMaxSearchLength, 64)
}

func repeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for range n {
		out = append(out, s...)
	}
	return string(out)
}
