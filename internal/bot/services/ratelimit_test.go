package services

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDelayForPlanSkipsNonFreePlan(t *testing.T) {
	svc := &RateLimitService{waitSeconds: 1}
	start := time.Now()
	if err := svc.DelayForPlan(context.Background(), "premium"); err != nil {
		t.Fatalf("DelayForPlan() error = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("DelayForPlan() elapsed = %v, want quick return", elapsed)
	}
}

func TestDelayForPlanRespectsContextCancellation(t *testing.T) {
	svc := &RateLimitService{waitSeconds: 1}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := svc.DelayForPlan(ctx, "free")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DelayForPlan() error = %v, want context.Canceled", err)
	}
}
