package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR connect: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	rows, err := pool.Query(ctx, "SELECT id, email, plan, daily_quota_limit FROM users ORDER BY created_at")
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR query: %v\n", err)
		os.Exit(1)
	}
	defer rows.Close()

	for rows.Next() {
		var id, email, plan string
		var limit *int
		if err := rows.Scan(&id, &email, &plan, &limit); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR scan: %v\n", err)
			os.Exit(1)
		}
		if limit == nil {
			fmt.Printf("id=%s email=%s plan=%s daily_quota_limit=NULL\n", id, email, plan)
		} else {
			fmt.Printf("id=%s email=%s plan=%s daily_quota_limit=%d\n", id, email, plan, *limit)
		}
	}

	// Also check user_daily_usage for today
	rows2, err := pool.Query(ctx, `
		SELECT u.id, u.email, u.plan, u.daily_quota_limit,
		       COALESCE(ud.total_used, 0) as total_used,
		       COALESCE(ud.telegram_used, 0) as telegram_used,
		       COALESCE(ud.web_used, 0) as web_used
		FROM users u
		LEFT JOIN user_daily_usage ud ON u.id = ud.user_id AND ud.usage_date = CURRENT_DATE
		ORDER BY u.created_at
	`)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR query2: %v\n", err)
		os.Exit(1)
	}
	defer rows2.Close()
	fmt.Println("\n--- Today's usage ---")
	for rows2.Next() {
		var id, email, plan string
		var limit *int
		var totalUsed, telegramUsed, webUsed int
		if err := rows2.Scan(&id, &email, &plan, &limit, &totalUsed, &telegramUsed, &webUsed); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR scan2: %v\n", err)
			os.Exit(1)
		}
		limitStr := "NULL"
		if limit != nil {
			limitStr = fmt.Sprintf("%d", *limit)
		}
		fmt.Printf("id=%s email=%s plan=%s limit=%s total_used=%d telegram=%d web=%d\n", id, email, plan, limitStr, totalUsed, telegramUsed, webUsed)
	}
}
