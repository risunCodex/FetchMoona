package services

import (
	"context"
	"encoding/json"
	"strings"

	"fetchmoona/internal/availability"

	"github.com/jackc/pgx/v5/pgxpool"
)

func IsTelegramServiceBlocked(ctx context.Context, db *pgxpool.Pool) bool {
	if db == nil {
		return false
	}
	rows, err := db.Query(ctx, `
		SELECT key, value
		FROM public.system_config
		WHERE key IN ('fetchmoona.availability.mode', 'fetchmoona.availability.disabled_services')`)
	if err != nil {
		return false
	}
	defer rows.Close()

	mode := availability.ModeAvailable
	disabled := map[string]bool{}

	for rows.Next() {
		var key string
		var raw json.RawMessage
		if scanErr := rows.Scan(&key, &raw); scanErr != nil {
			continue
		}
		switch strings.TrimSpace(key) {
		case "fetchmoona.availability.mode":
			var m string
			if err := json.Unmarshal(raw, &m); err == nil {
				mode = availability.Mode(strings.TrimSpace(m))
			}
		case "fetchmoona.availability.disabled_services":
			var list []string
			if err := json.Unmarshal(raw, &list); err == nil {
				for _, item := range list {
					disabled[strings.ToLower(strings.TrimSpace(item))] = true
				}
			}
		}
	}

	if mode == availability.ModeMaintenance {
		return true
	}
	if mode == availability.ModeHalfMaintenance {
		return disabled[string(availability.ServiceTelegram)]
	}
	return false
}
