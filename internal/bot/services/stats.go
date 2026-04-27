package services

import (
	"context"

	"fetchmoona/internal/bot/config"

	"github.com/jackc/pgx/v5/pgxpool"
)

type StatsService struct {
	db *pgxpool.Pool
}

type GlobalStats struct {
	TotalUsers     int
	VIPUsers       int
	TotalDownloads int
	SuccessRate    float64
	TodayDownloads int
	TodayUsers     int
}

func NewStatsService(cfg *config.Config) *StatsService {
	pool, _ := pgxpool.New(context.Background(), cfg.DatabaseURL)
	return &StatsService{db: pool}
}

func (s *StatsService) GetGlobal(ctx context.Context) (*GlobalStats, error) {
	var stats GlobalStats

	err := s.db.QueryRow(ctx, `
		SELECT 
			COUNT(DISTINCT u.id) as total_users,
			COUNT(DISTINCT u.id) FILTER (WHERE u.tier = 'premium') as vip_users,
			COUNT(e.id) FILTER (WHERE e.event_type = 'download') as total_downloads,
			COALESCE(AVG(CASE WHEN e.status = 'success' THEN 1.0 ELSE 0.0 END) * 100, 0) as success_rate,
			COUNT(e.id) FILTER (WHERE e.event_type = 'download' AND e.created_at > NOW() - INTERVAL '1 day') as today_downloads,
			COUNT(DISTINCT u.id) FILTER (WHERE u.created_at > NOW() - INTERVAL '1 day') as today_users
		FROM accounts.users u
		LEFT JOIN metrics.events e ON u.id = e.user_id
	`).Scan(&stats.TotalUsers, &stats.VIPUsers, &stats.TotalDownloads, &stats.SuccessRate, &stats.TodayDownloads, &stats.TodayUsers)

	return &stats, err
}
