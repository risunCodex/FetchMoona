package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"fetchmoona/internal/bot/config"

	"github.com/jackc/pgx/v5/pgxpool"
)

type ReferralService struct {
	db  *pgxpool.Pool
	cfg *config.Config
}

type ReferralStats struct {
	Code        string
	CurrentUses int
	MaxUses     int
}

func NewReferralService(cfg *config.Config) *ReferralService {
	pool, _ := pgxpool.New(context.Background(), cfg.DatabaseURL)
	return &ReferralService{db: pool, cfg: cfg}
}

func (s *ReferralService) GetOrCreateCode(ctx context.Context, userID string) (string, error) {
	var code string
	err := s.db.QueryRow(ctx, `
		SELECT code FROM accounts.referral_codes WHERE created_by = $1 AND is_active = true LIMIT 1
	`, userID).Scan(&code)

	if err == nil {
		return code, nil
	}

	// Generate new code
	code = generateCode()
	_, err = s.db.Exec(ctx, `
		INSERT INTO accounts.referral_codes (code, created_by, reward_tier, max_uses, used_count, active, expires_at)
		VALUES ($1, $2, 'premium', 999, 0, true, $3)
	`, code, userID, time.Now().Add(365*24*time.Hour))

	return code, err
}

func (s *ReferralService) GetStats(ctx context.Context, userID string) (*ReferralStats, error) {
	var stats ReferralStats
	err := s.db.QueryRow(ctx, `
		SELECT code, used_count, max_uses FROM accounts.referral_codes WHERE created_by = $1 AND is_active = true LIMIT 1
	`, userID).Scan(&stats.Code, &stats.CurrentUses, &stats.MaxUses)
	return &stats, err
}

func (s *ReferralService) Redeem(ctx context.Context, userID string, code string) error {
	// Check if code exists and is valid
	var codeID string
	var maxUses, usedCount int
	var rewardTier string

	err := s.db.QueryRow(ctx, `
		SELECT id, max_uses, used_count, reward_tier 
		FROM accounts.referral_codes 
		WHERE code = $1 AND is_active = true AND (expires_at IS NULL OR expires_at > NOW())
	`, code).Scan(&codeID, &maxUses, &usedCount, &rewardTier)

	if err != nil {
		return fmt.Errorf("kode tidak valid atau sudah kadaluarsa")
	}

	if usedCount >= maxUses {
		return fmt.Errorf("kode sudah mencapai batas penggunaan")
	}

	// Check if user already redeemed
	var exists bool
	s.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM accounts.referral_redemptions WHERE code_id = $1 AND user_id = $2)
	`, codeID, userID).Scan(&exists)

	if exists {
		return fmt.Errorf("kode sudah pernah digunakan")
	}

	// Redeem: update user tier and increment usage
	_, err = s.db.Exec(ctx, `
		WITH redemption AS (
			INSERT INTO accounts.referral_redemptions (code_id, user_id) VALUES ($1, $2)
		),
		update_code AS (
			UPDATE accounts.referral_codes SET used_count = used_count + 1 WHERE id = $1
		)
		UPDATE accounts.users 
		SET tier = $3, tier_expires_at = NOW() + INTERVAL '30 days'
		WHERE id = $2
	`, codeID, userID, rewardTier)

	return err
}

func generateCode() string {
	b := make([]byte, 4)
	rand.Read(b)
	return "REF" + hex.EncodeToString(b)
}
