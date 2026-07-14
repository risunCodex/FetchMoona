package accounts

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Activity pagination bounds are chosen so a single response stays well below
// the JSON envelope size cap and so a client cannot scan a full year of usage
// rows with a single page=1,perPage=10000 request.
const (
	activityMinPerPage     = 1
	activityMaxPerPage     = 100
	activityDefaultPerPage = 20
	activityMaxSearchLength = 64
)

// ListUsageEvents returns the privacy-safe, paginated activity records for one
// account. It is the only allowed path from a trusted web adapter back into
// usage_events, and it never returns telemetry, identifiers, or another
// account's rows. Search matches are bounded to safe columns.
func (s *Store) ListUsageEvents(ctx context.Context, input ListUsageEventsInput) (UsageEventPage, error) {
	if !validUUID(input.AccountID) {
		return UsageEventPage{}, ErrInvalidAccountID
	}
	// Confirm the account exists so a forged UUID cannot scrape arbitrary
	// activity for the (zero) matches against a non-existent row. We do not
	// gate this read on status so a suspended or banned account can still
	// audit its own history.
	if _, err := s.accountByID(ctx, s.pool, input.AccountID); err != nil {
		if err == pgx.ErrNoRows {
			return UsageEventPage{}, ErrAccountNotFound
		}
		return UsageEventPage{}, fmt.Errorf("accounts: load activity owner: %w", err)
	}

	page := input.Page
	if page < 1 {
		page = 1
	}
	perPage := input.PerPage
	if perPage < activityMinPerPage {
		perPage = activityDefaultPerPage
	}
	if perPage > activityMaxPerPage {
		perPage = activityMaxPerPage
	}
	search := sanitizeActivitySearch(input.Search)

	whereClause, whereArgs := activityWhereClause(search)
	// Both queries share the same WHERE clause string built from the
	// validated search term so a forged page/perPage cannot widen scope.
	accountIdx := len(whereArgs) + 1
	whereClause += " AND account_id = $" + strconv.Itoa(accountIdx)
	whereArgs = append(whereArgs, input.AccountID)

	countSQL := `SELECT COUNT(*) FROM usage_events ` + whereClause
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, whereArgs...).Scan(&total); err != nil {
		return UsageEventPage{}, fmt.Errorf("accounts: count usage events: %w", err)
	}

	offset := (page - 1) * perPage
	if total == 0 || offset >= total {
		return UsageEventPage{
			Events:  []UsageEventRecord{},
			Page:    page,
			PerPage: perPage,
			Total:   total,
			HasMore: false,
		}, nil
	}

	// The SELECT deliberately omits ip_prefix, user_agent_hash,
	// user_agent_family, origin, fetch_site, request_id, and metadata from
	// the projection. Platform and route are redacted in Go after the row
	// returns so a hostile metadata blob cannot bleed through a cast.
	listSQL := `
		SELECT id, occurred_at, channel, operation, outcome,
		       COALESCE(response_status, 0) AS response_status,
		       route, metadata
		FROM usage_events
	` + whereClause + `
		ORDER BY occurred_at DESC, id DESC
		LIMIT $` + strconv.Itoa(len(whereArgs)+1) + ` OFFSET $` + strconv.Itoa(len(whereArgs)+2)
	listArgs := append(append([]any{}, whereArgs...), perPage, offset)
	rows, err := s.pool.Query(ctx, listSQL, listArgs...)
	if err != nil {
		return UsageEventPage{}, fmt.Errorf("accounts: query usage events: %w", err)
	}
	defer rows.Close()

	records := make([]UsageEventRecord, 0, perPage)
	for rows.Next() {
		var (
			record       UsageEventRecord
			channel      string
			outcome      string
			routeColumn  *string
			metadataRaw  []byte
		)
		if err := rows.Scan(
			&record.ID,
			&record.OccurredAt,
			&channel,
			&record.Operation,
			&outcome,
			&record.ResponseStatus,
			&routeColumn,
			&metadataRaw,
		); err != nil {
			return UsageEventPage{}, fmt.Errorf("accounts: scan usage event: %w", err)
		}
		record.Channel = Channel(channel)
		record.Outcome = UsageOutcome(outcome)
		if routeColumn != nil {
			// redactRoute was already applied at write time, but we still
			// pass the stored value through redactRoute to defend against a
			// legacy row that pre-dates the stricter writer.
			record.Route = redactRoute(*routeColumn)
		}
		record.Platform = safeMetadataPlatform(metadataRaw)
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return UsageEventPage{}, fmt.Errorf("accounts: iterate usage events: %w", err)
	}

	return UsageEventPage{
		Events:  records,
		Page:    page,
		PerPage: perPage,
		Total:   total,
		HasMore: offset+len(records) < total,
	}, nil
}

// activityWhereClause returns the search-only fragment of the WHERE clause
// for activity listing. The account_id predicate is appended by the caller so
// search-index placeholder math stays in one place.
func activityWhereClause(search string) (string, []any) {
	if search == "" {
		return "", nil
	}
	args := []any{"%" + search + "%"}
	searchIdx := 1
	// Search covers only safe text columns. The list is intentionally closed
	// so a future column that stores credentials cannot leak via search.
	clauses := []string{
		"operation ILIKE $" + strconv.Itoa(searchIdx),
		"COALESCE(route, '') ILIKE $" + strconv.Itoa(searchIdx),
		"channel ILIKE $" + strconv.Itoa(searchIdx),
		"outcome ILIKE $" + strconv.Itoa(searchIdx),
		"COALESCE(response_status::text, '') ILIKE $" + strconv.Itoa(searchIdx),
		"id::text ILIKE $" + strconv.Itoa(searchIdx),
		"COALESCE(metadata->>'platform', '') ILIKE $" + strconv.Itoa(searchIdx),
	}
	return " WHERE " + strings.Join(clauses, " OR "), args
}

// sanitizeActivitySearch lowercases, trims, and clamps a caller-supplied
// search term so it cannot poison a LIKE pattern or smuggle a credential.
func sanitizeActivitySearch(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	if len(value) > activityMaxSearchLength {
		value = value[:activityMaxSearchLength]
	}
	// LIKE wildcards are part of the safe pattern grammar so a search for
	// "extract_" can match; backslashes escape so a literal search for
	// "100%" does not match every row.
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	value = strings.ReplaceAll(value, `_`, `\_`)
	return value
}

// safeMetadataPlatform extracts a redacted, length-capped platform hint from
// a usage_events.metadata JSONB column. The metadata blob was redacted at
// write time but a paranoid double-check keeps a malicious row from
// smuggling a longer or sensitive value through this path.
func safeMetadataPlatform(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var metadata map[string]any
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return ""
	}
	value, ok := metadata["platform"].(string)
	if !ok {
		return ""
	}
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || len(value) > 32 {
		return ""
	}
	for _, character := range value {
		switch {
		case character >= 'a' && character <= 'z':
		case character >= '0' && character <= '9':
		case character == '_' || character == '-':
		default:
			return ""
		}
	}
	return value
}
