package caches

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/hashicorp/golang-lru/v2"
	"github.com/rs/zerolog/log"
)

var ErrCacheNotFound = errors.New("not found in cache")

type CacheConnector interface {
	Id() string
	Store(ctx context.Context, key string, object string, ttl time.Duration) error
	Receive(ctx context.Context, key string) ([]byte, error)
	Initialize() error
}

type cacheItem struct {
	object   string
	expireAt *time.Time
}

func (item cacheItem) expired() bool {
	return item.expireAt != nil && !time.Now().Before(*item.expireAt)
}

type InMemoryConnector struct {
	id                    string
	cache                 *lru.Cache[string, cacheItem]
	expiredRemoveInterval time.Duration
}

func (i *InMemoryConnector) Initialize() error {
	go i.removeExpired()
	return nil
}

func NewInMemoryConnector(id string, config *config.MemoryCacheConnectorConfig) (*InMemoryConnector, error) {
	cache, err := lru.New[string, cacheItem](config.MaxItems)
	if err != nil {
		log.Error().Err(err).Msgf("couldn't create a memory cache connector with id %s", id)
		return nil, fmt.Errorf("couldn't create a memory cache connector with id %s, reason - %s", id, err.Error())
	}

	connector := &InMemoryConnector{
		id:                    id,
		cache:                 cache,
		expiredRemoveInterval: config.ExpiredRemoveInterval,
	}

	return connector, nil
}

func (i *InMemoryConnector) Id() string {
	return i.id
}

func (i *InMemoryConnector) Store(_ context.Context, key string, object string, ttl time.Duration) error {
	var expiredAt *time.Time
	if ttl > 0 {
		expiredAt = new(time.Now().Add(ttl))
	}

	i.cache.Add(key, cacheItem{object: object, expireAt: expiredAt})

	return nil
}

func (i *InMemoryConnector) Receive(_ context.Context, key string) ([]byte, error) {
	item, ok := i.cache.Get(key)
	if !ok || item.expired() {
		return nil, ErrCacheNotFound
	}
	return []byte(item.object), nil
}

func (i *InMemoryConnector) removeExpired() {
	for {
		<-time.After(i.expiredRemoveInterval)

		for _, key := range i.cache.Keys() {
			if item, ok := i.cache.Peek(key); ok && item.expired() {
				i.cache.Remove(key)
			}
		}
	}
}

var _ CacheConnector = (*InMemoryConnector)(nil)
