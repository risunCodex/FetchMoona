package config

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type ConfigService struct {
	pool     *pgxpool.Pool
	cache    map[string]interface{}
	cacheMu  sync.RWMutex
	cacheExp time.Time
	cacheTTL time.Duration
	logger   *slog.Logger
}

func NewConfigService(pool *pgxpool.Pool, logger *slog.Logger) *ConfigService {
	return &ConfigService{
		pool:     pool,
		cache:    make(map[string]interface{}),
		cacheTTL: 30 * time.Second,
		logger:   logger,
	}
}

func (c *ConfigService) Get(key string) (interface{}, error) {
	// Try cache
	c.cacheMu.RLock()
	if time.Now().Before(c.cacheExp) {
		if val, ok := c.cache[key]; ok {
			c.cacheMu.RUnlock()
			return val, nil
		}
	}
	c.cacheMu.RUnlock()

	// Try database
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	var valueJSON []byte
	err := c.pool.QueryRow(ctx, `SELECT value FROM public.system_config WHERE key = $1`, key).Scan(&valueJSON)
	if err == nil {
		var val interface{}
		if err := json.Unmarshal(valueJSON, &val); err == nil {
			c.setCached(key, val)
			return val, nil
		}
	}

	// Fallback to env var
	envVal := os.Getenv(key)
	if envVal == "" {
		return nil, fmt.Errorf("config %s not found in DB and env var not set", key)
	}

	if c.logger != nil {
		c.logger.Warn("Using env var fallback for config", "key", key, "reason", err.Error())
	}
	return envVal, nil
}

func (c *ConfigService) MustGet(key string) interface{} {
	val, err := c.Get(key)
	if err != nil {
		panic(fmt.Sprintf("FATAL: Required config %s not available: %v", key, err))
	}
	return val
}

func (c *ConfigService) GetOrDefault(key string, defaultVal interface{}) interface{} {
	val, err := c.Get(key)
	if err != nil {
		if c.logger != nil {
			c.logger.Info("Using default for optional config", "key", key, "default", defaultVal)
		}
		return defaultVal
	}
	return val
}

func (c *ConfigService) Reload() {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.cache = make(map[string]interface{})
	c.cacheExp = time.Time{}
	if c.logger != nil {
		c.logger.Info("Config cache cleared")
	}
}

func (c *ConfigService) setCached(key string, val interface{}) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.cache[key] = val
	c.cacheExp = time.Now().Add(c.cacheTTL)
}
