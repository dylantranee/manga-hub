package infra

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
)

// redisOpTimeout bounds every cache call so a slow or dead Redis costs a
// request at most this much before it falls back to the catalog.
const redisOpTimeout = 200 * time.Millisecond

// tombstoneTTL is how long Delete blocks re-caching a record. It covers a
// details request that read the catalog before a release and writes the
// cache after it: that late Set finds the tombstone and is dropped.
const tombstoneTTL = 2 * time.Second

// RedisCache implements domain.MangaCache in Redis. Each record is stored as
// JSON under keyPrefix+id (production uses "manga:") with a TTL. Delete leaves
// an empty tombstone instead of removing the key, and Set only writes when
// the key is absent (SET NX), so a stale write cannot follow an invalidation.
type RedisCache struct {
	rdb       *redis.Client
	keyPrefix string
	ttl       time.Duration
}

// NewRedisCache creates a client for addr. It does not connect: the backend
// starts even if Redis is down, and calls then fail fast.
func NewRedisCache(addr, keyPrefix string, ttl time.Duration) *RedisCache {
	rdb := redis.NewClient(&redis.Options{
		Addr:         addr,
		DialTimeout:  redisOpTimeout,
		ReadTimeout:  redisOpTimeout,
		WriteTimeout: redisOpTimeout,
		// No retries: a miss is cheaper than waiting.
		MaxRetries:    -1,
		DialerRetries: 1,
	})
	return &RedisCache{rdb: rdb, keyPrefix: keyPrefix, ttl: ttl}
}

// Close releases the client's connections.
func (c *RedisCache) Close() error { return c.rdb.Close() }

// cachedManga is the stored JSON shape, decoupled from the domain struct.
type cachedManga struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Author        string   `json:"author"`
	Genres        []string `json:"genres"`
	Status        string   `json:"status"`
	TotalChapters int      `json:"total_chapters"`
	Description   string   `json:"description"`
}

func (c *RedisCache) Get(ctx context.Context, id string) (domain.Manga, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	raw, err := c.rdb.Get(ctx, c.keyPrefix+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return domain.Manga{}, false, nil
	}
	if err != nil {
		return domain.Manga{}, false, err
	}
	if len(raw) == 0 { // tombstone left by Delete
		return domain.Manga{}, false, nil
	}
	var v cachedManga
	if err := json.Unmarshal(raw, &v); err != nil {
		return domain.Manga{}, false, err
	}
	return domain.Manga{
		ID: v.ID, Title: v.Title, Author: v.Author, Genres: v.Genres,
		Status: v.Status, TotalChapters: v.TotalChapters, Description: v.Description,
	}, true, nil
}

func (c *RedisCache) Set(ctx context.Context, m domain.Manga) error {
	raw, err := json.Marshal(cachedManga{
		ID: m.ID, Title: m.Title, Author: m.Author, Genres: m.Genres,
		Status: m.Status, TotalChapters: m.TotalChapters, Description: m.Description,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	// NX: never overwrite a tombstone (or a fresher record).
	return c.rdb.SetNX(ctx, c.keyPrefix+m.ID, raw, c.ttl).Err()
}

func (c *RedisCache) Delete(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	return c.rdb.Set(ctx, c.keyPrefix+id, "", tombstoneTTL).Err()
}
