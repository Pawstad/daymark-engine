package cache

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Pawstad/daymark-engine/config"
)

var (
	ErrCacheMiss  = errors.New("cache miss")
	ErrInvalidTTL = errors.New("ttl must be positive")
)

// incrWithTTLScript atomically increments a counter and ensures a TTL is always attached,
// self-healing any key left without expiration (PTTL == -1) so clients cannot be locked out forever.
var incrWithTTLScript = redis.NewScript(`
local current = redis.call("INCR", KEYS[1])
if current == 1 or redis.call("PTTL", KEYS[1]) == -1 then
    redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return current
`)

type Client struct {
	rdb *redis.Client
}

// NewWithoutPing constructs a Redis client without performing an initial startup ping.
func NewWithoutPing(cfg config.RedisConfig) *Client {
	return &Client{
		rdb: redis.NewClient(&redis.Options{
			Addr:     cfg.Addr(),
			Password: cfg.Password,
			DB:       cfg.DB,
		}),
	}
}

func New(ctx context.Context, cfg config.RedisConfig) (*Client, error) {
	c := NewWithoutPing(cfg)
	if err := c.rdb.Ping(ctx).Err(); err != nil {
		_ = c.rdb.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return c, nil
}

func (c *Client) Ping(ctx context.Context) error {
	return c.rdb.Ping(ctx).Err()
}

func (c *Client) Get(ctx context.Context, key string) (string, error) {
	val, err := c.rdb.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrCacheMiss
	}
	return val, err
}

func (c *Client) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	return c.rdb.Set(ctx, key, value, ttl).Err()
}

func (c *Client) Delete(ctx context.Context, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	return c.rdb.Del(ctx, keys...).Err()
}

// IncrWithTTL atomically increments a rate-limit counter and ensures an expiration window.
func (c *Client) IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	ttlMillis := ttl.Milliseconds()
	if ttlMillis <= 0 {
		return 0, ErrInvalidTTL
	}
	return incrWithTTLScript.Run(ctx, c.rdb, []string{key}, ttlMillis).Int64()
}

func (c *Client) Close() error {
	return c.rdb.Close()
}
