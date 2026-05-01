package services

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

type StatsService struct {
	db *pgxpool.Pool
}

type GlobalStats struct {
	TotalUsers     int
	PremiumUsers   int
	TotalDownloads int
	TodayUsers     int
}

func NewStatsService(pool *pgxpool.Pool) *StatsService {
	return &StatsService{db: pool}
}

func (s *StatsService) GetGlobal(ctx context.Context) (*GlobalStats, error) {
	var stats GlobalStats

	err := s.db.QueryRow(ctx, `
		SELECT
			COUNT(*) as total_users,
			COUNT(*) FILTER (WHERE plan IN ('premium', 'vip')) as premium_users,
			COALESCE(SUM(total_downloads), 0) as total_downloads,
			COUNT(*) FILTER (WHERE created_at > NOW() - INTERVAL '1 day') as today_users
		FROM public.telegram_users
	`).Scan(&stats.TotalUsers, &stats.PremiumUsers, &stats.TotalDownloads, &stats.TodayUsers)

	return &stats, err
}
