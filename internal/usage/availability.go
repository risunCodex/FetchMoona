package usage

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Mode string

const (
	ModeAvailable       Mode = "available"
	ModeMaintenance     Mode = "maintenance"
	ModeHalfMaintenance Mode = "half_maintenance"
)

type ServiceKind string

const (
	ServiceAPIKey   ServiceKind = "apikey"
	ServiceTelegram ServiceKind = "telegram"
	ServiceDownaria ServiceKind = "downaria"
)

type AvailState struct {
	Mode              Mode
	DisabledServices  map[ServiceKind]bool
	DisabledPlatforms map[string]bool
	UpdatedAt         time.Time
}

type ServiceReader interface {
	Current(ctx context.Context) AvailState
	IsBlocked(ctx context.Context, service ServiceKind) bool
	IsPlatformBlocked(ctx context.Context, platform string) bool
}

type AvailService struct {
	pool       *pgxpool.Pool
	refreshTTL time.Duration

	mu       sync.RWMutex
	cached   AvailState
	cachedAt time.Time
}

func NewAvailService(pool *pgxpool.Pool, refreshTTL time.Duration) *AvailService {
	if refreshTTL <= 0 {
		refreshTTL = 15 * time.Second
	}
	return &AvailService{
		pool:       pool,
		refreshTTL: refreshTTL,
		cached:     AvailState{Mode: ModeAvailable, DisabledServices: map[ServiceKind]bool{}, DisabledPlatforms: map[string]bool{}},
	}
}

func (s *AvailService) Current(ctx context.Context) AvailState {
	if s == nil || s.pool == nil {
		return AvailState{Mode: ModeAvailable, DisabledServices: map[ServiceKind]bool{}, DisabledPlatforms: map[string]bool{}}
	}

	s.mu.RLock()
	if time.Since(s.cachedAt) < s.refreshTTL {
		state := cloneAvailState(s.cached)
		s.mu.RUnlock()
		return state
	}
	s.mu.RUnlock()

	state := s.readFromDB(ctx)
	s.mu.Lock()
	s.cached = state
	s.cachedAt = time.Now()
	s.mu.Unlock()
	return cloneAvailState(state)
}

func (s *AvailService) IsBlocked(ctx context.Context, service ServiceKind) bool {
	state := s.Current(ctx)
	switch state.Mode {
	case ModeMaintenance:
		return true
	case ModeHalfMaintenance:
		return state.DisabledServices[service]
	default:
		return false
	}
}

func (s *AvailService) IsPlatformBlocked(ctx context.Context, platform string) bool {
	normalized := strings.TrimSpace(strings.ToLower(platform))
	if normalized == "" {
		return false
	}
	state := s.Current(ctx)
	return state.DisabledPlatforms[normalized]
}

func (s *AvailService) readFromDB(ctx context.Context) AvailState {
	state := AvailState{Mode: ModeAvailable, DisabledServices: map[ServiceKind]bool{}, DisabledPlatforms: map[string]bool{}}
	if s.pool == nil {
		return state
	}

	rows, err := s.pool.Query(ctx, `
		SELECT key, value
		FROM public.system_config
		WHERE key IN ('fetchmoona.availability.mode', 'fetchmoona.availability.disabled_services')`)
	if err != nil {
		return state
	}
	defer rows.Close()

	for rows.Next() {
		var key string
		var raw json.RawMessage
		if scanErr := rows.Scan(&key, &raw); scanErr != nil {
			continue
		}
		switch strings.TrimSpace(key) {
		case "fetchmoona.availability.mode":
			var mode string
			if err := json.Unmarshal(raw, &mode); err == nil {
				switch Mode(strings.TrimSpace(mode)) {
				case ModeAvailable, ModeMaintenance, ModeHalfMaintenance:
					state.Mode = Mode(strings.TrimSpace(mode))
				}
			}
		case "fetchmoona.availability.disabled_services":
			var list []string
			if err := json.Unmarshal(raw, &list); err == nil {
				for _, item := range list {
					svc := ServiceKind(strings.TrimSpace(strings.ToLower(item)))
					if svc == ServiceAPIKey || svc == ServiceTelegram || svc == ServiceDownaria {
						state.DisabledServices[svc] = true
					}
				}
			}
		}
	}

	platformRows, err := s.pool.Query(ctx, `
		SELECT name, enabled
		FROM public.platforms`)
	if err == nil {
		defer platformRows.Close()
		for platformRows.Next() {
			var name string
			var enabled bool
			if scanErr := platformRows.Scan(&name, &enabled); scanErr != nil {
				continue
			}
			if !enabled {
				normalized := strings.TrimSpace(strings.ToLower(name))
				if normalized != "" {
					state.DisabledPlatforms[normalized] = true
				}
			}
		}
	}

	return state
}

func cloneAvailState(input AvailState) AvailState {
	out := AvailState{
		Mode:              input.Mode,
		UpdatedAt:         input.UpdatedAt,
		DisabledServices:  map[ServiceKind]bool{},
		DisabledPlatforms: map[string]bool{},
	}
	for key, value := range input.DisabledServices {
		out.DisabledServices[key] = value
	}
	for key, value := range input.DisabledPlatforms {
		out.DisabledPlatforms[key] = value
	}
	return out
}
