package accounts

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	activityMinPerPage      = 1
	activityMaxPerPage      = 100
	activityDefaultPerPage  = 20
	activityMaxSearchLength = 64
)

func (s *Store) ListUsageEvents(ctx context.Context, input ListUsageEventsInput) (UsageEventPage, error) {
	if !validUUID(input.UserID) {
		return UsageEventPage{}, ErrInvalidUserID
	}
	if _, err := s.GetUser(ctx, input.UserID); err != nil {
		if err == pgx.ErrNoRows {
			return UsageEventPage{}, ErrUserNotFound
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
	accountIdx := len(whereArgs) + 1
	whereClause += " AND user_id = $" + strconv.Itoa(accountIdx)
	whereArgs = append(whereArgs, input.UserID)

	countSQL := `SELECT COUNT(*) FROM usage_events ` + whereClause
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, whereArgs...).Scan(&total); err != nil {
		return UsageEventPage{}, fmt.Errorf("accounts: count usage events: %w", err)
	}
	if total == 0 {
		return UsageEventPage{
			Events:  []UsageEventRecord{},
			Page:    page,
			PerPage: perPage,
			Total:   0,
			HasMore: false,
		}, nil
	}

	offset := (page - 1) * perPage
	if offset >= total {
		return UsageEventPage{
			Events:  []UsageEventRecord{},
			Page:    page,
			PerPage: perPage,
			Total:   total,
			HasMore: false,
		}, nil
	}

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
		var record UsageEventRecord
		var channel, outcome string
		var routeRaw, metadataRaw *[]byte
		if err := rows.Scan(&record.ID, &record.OccurredAt, &channel, &record.Operation,
			&outcome, &record.ResponseStatus, &routeRaw, &metadataRaw); err != nil {
			return UsageEventPage{}, fmt.Errorf("accounts: scan usage event: %w", err)
		}
		record.Route = safeRoute(routeRaw)
		record.Outcome = safeOutcome(outcome)
		if metadataRaw != nil {
			record.Platform = safeMetadataPlatform(*metadataRaw)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return UsageEventPage{}, fmt.Errorf("accounts: iterate usage events: %w", err)
	}
	// If the SQL query found no rows but offset is within range, return empty
	// results with correct pagination.
	return UsageEventPage{
		Events:  records,
		Page:    page,
		PerPage: perPage,
		Total:   total,
		HasMore: offset+perPage < total,
	}, nil
}

func sanitizeActivitySearch(value string) string {
	if value == "" {
		return ""
	}
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) > activityMaxSearchLength {
		value = value[:activityMaxSearchLength]
	}
	// Escape LIKE metacharacters so a literal search for "100%" does not
	// match every row, and "100_" does not match "1001".
	value = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
	return value
}

func activityWhereClause(search string) (string, []any) {
	if search == "" {
		return "", nil
	}
	args := []any{"%" + search + "%"}
	return " WHERE (" + strings.Join([]string{
		"operation ILIKE $1",
		"COALESCE(route, '') ILIKE $1",
		"channel ILIKE $1",
		"outcome ILIKE $1",
		"COALESCE(response_status::text, '') ILIKE $1",
	}, " OR ") + ")", args
}

func safeRoute(route *[]byte) string {
	if route == nil {
		return ""
	}
	s := string(*route)
	if len(s) > 128 || strings.Contains(s, "?") {
		s = s[:128]
		if idx := strings.Index(s, "?"); idx > 0 {
			s = s[:idx]
		}
	}
	return s
}

func safeOutcome(outcome string) UsageOutcome {
	outcome = strings.ToLower(strings.TrimSpace(outcome))
	switch outcome {
	case "allowed":
		return UsageAllowed
	case "denied":
		return UsageDenied
	default:
		return ""
	}
}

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
	if len(value) > 32 {
		return ""
	}
	for _, c := range value {
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return ""
		}
	}
	return value
}
