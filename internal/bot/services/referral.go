package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"fetchmoona/internal/bot/models"

	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrCodeInvalid     = errors.New("referral_code_invalid")
	ErrCodeExhausted   = errors.New("referral_code_exhausted")
	ErrAlreadyRedeemed = errors.New("referral_already_redeemed")
)

type ReferralService struct {
	db *pgxpool.Pool
}

type ReferralStats struct {
	Code        string
	CurrentUses int
	MaxUses     int
}

func NewReferralService(pool *pgxpool.Pool) *ReferralService {
	return &ReferralService{db: pool}
}

func (s *ReferralService) GetOrCreateCode(ctx context.Context, userID string) (string, error) {
	var code string
	err := s.db.QueryRow(ctx, `
		SELECT code FROM public.referral_codes WHERE created_by = $1 AND active = true LIMIT 1
	`, userID).Scan(&code)

	if err == nil {
		return code, nil
	}

	code = generateCode()
	_, err = s.db.Exec(ctx, `
		INSERT INTO public.referral_codes (code, created_by, reward_tier, max_uses, used_count, active, expires_at)
		VALUES ($1, $2, $3, 999, 0, true, $4)
	`, code, userID, models.TierPremium, time.Now().Add(365*24*time.Hour))

	return code, err
}

func (s *ReferralService) GetStats(ctx context.Context, userID string) (*ReferralStats, error) {
	var stats ReferralStats
	err := s.db.QueryRow(ctx, `
		SELECT code, used_count, max_uses FROM public.referral_codes WHERE created_by = $1 AND active = true LIMIT 1
	`, userID).Scan(&stats.Code, &stats.CurrentUses, &stats.MaxUses)
	return &stats, err
}

func (s *ReferralService) Redeem(ctx context.Context, userID string, code string) error {
	var codeID string
	var maxUses, usedCount int
	var rewardTier string

	err := s.db.QueryRow(ctx, `
		SELECT id, max_uses, used_count, reward_tier 
		FROM public.referral_codes 
		WHERE code = $1 AND active = true AND (expires_at IS NULL OR expires_at > NOW())
	`, code).Scan(&codeID, &maxUses, &usedCount, &rewardTier)

	if err != nil {
		return ErrCodeInvalid
	}

	if usedCount >= maxUses {
		return ErrCodeExhausted
	}

	var exists bool
	s.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM public.referral_redemptions WHERE code_id = $1 AND user_id = $2)
	`, codeID, userID).Scan(&exists)

	if exists {
		return ErrAlreadyRedeemed
	}

	_, err = s.db.Exec(ctx, `
		WITH redemption AS (
			INSERT INTO public.referral_redemptions (code_id, user_id) VALUES ($1, $2)
		),
		update_code AS (
			UPDATE public.referral_codes SET used_count = used_count + 1 WHERE id = $1
		)
		UPDATE public.users 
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
