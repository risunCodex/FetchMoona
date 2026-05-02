package availability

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

type Service string

const (
	ServiceAPIKey   Service = "apikey"
	ServiceTelegram Service = "telegram"
	ServiceDownaria Service = "downaria"
)

type State struct {
	Mode              Mode
	DisabledServices  map[Service]bool
	DisabledPlatforms map[string]bool
	UpdatedAt         time.Time
}

type ServiceReader interface {
	Current(ctx context.Context) State
	IsBlocked(ctx context.Context, service Service) bool
	IsPlatformBlocked(ctx context.Context, platform string) bool
}

type DBService struct {
	pool       *pgxpool.Pool
	refreshTTL time.Duration

	mu       sync.RWMutex
	cached   State
	cachedAt time.Time
}

func NewDBService(pool *pgxpool.Pool, refreshTTL time.Duration) *DBService {
	if refreshTTL <= 0 {
		refreshTTL = 15 * time.Second
	}
	return &DBService{
		pool:       pool,
		refreshTTL: refreshTTL,
		cached:     State{Mode: ModeAvailable, DisabledServices: map[Service]bool{}, DisabledPlatforms: map[string]bool{}},
	}
}

func (s *DBService) Current(ctx context.Context) State {
	if s == nil || s.pool == nil {
		return State{Mode: ModeAvailable, DisabledServices: map[Service]bool{}, DisabledPlatforms: map[string]bool{}}
	}

	s.mu.RLock()
	if time.Since(s.cachedAt) < s.refreshTTL {
		state := cloneState(s.cached)
		s.mu.RUnlock()
		return state
	}
	s.mu.RUnlock()

	state := s.readFromDB(ctx)
	s.mu.Lock()
	s.cached = state
	s.cachedAt = time.Now()
	s.mu.Unlock()
	return cloneState(state)
}

func (s *DBService) IsBlocked(ctx context.Context, service Service) bool {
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

func (s *DBService) IsPlatformBlocked(ctx context.Context, platform string) bool {
	normalized := strings.TrimSpace(strings.ToLower(platform))
	if normalized == "" {
		return false
	}
	state := s.Current(ctx)
	return state.DisabledPlatforms[normalized]
}

func (s *DBService) readFromDB(ctx context.Context) State {
	state := State{Mode: ModeAvailable, DisabledServices: map[Service]bool{}, DisabledPlatforms: map[string]bool{}}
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
					svc := Service(strings.TrimSpace(strings.ToLower(item)))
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

func cloneState(input State) State {
	out := State{
		Mode:              input.Mode,
		UpdatedAt:         input.UpdatedAt,
		DisabledServices:  map[Service]bool{},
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
