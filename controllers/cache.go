package controllers

import (
	"context"
	"fmt"
	"log"
	"time"

	"vega-backend/config"
)


func anonymousLinkCacheKey(hash string) string {
	return fmt.Sprintf("link:r:%s", hash)
}

func memberLinkCacheKey(routeID, hash string) string {
	return fmt.Sprintf("link:@%s:%s", routeID, hash)
}

func cacheKeyFor(userID, routeID *string, hash string) (string, bool) {
	if userID == nil {
		return anonymousLinkCacheKey(hash), true
	}
	if routeID != nil {
		return memberLinkCacheKey(*routeID, hash), true
	}
	return "", false
}

const linkCacheIdentity = `l.user_id, u.route_id, l.hash`

func invalidateCacheKey(ctx context.Context, key string) {
	deleteCacheKeys(ctx, key)
	scheduleCacheKeyDeletion(key)
}

func invalidateLinkCacheByHash(ctx context.Context, userID *string, hash string) {
	if config.Redis == nil {
		return
	}

	var routeID *string
	if userID != nil {
		if err := config.DB.QueryRow(ctx, "SELECT route_id FROM users WHERE id = $1", *userID).Scan(&routeID); err != nil {
			log.Printf("Warning: Failed to read route ID for cache invalidation: %v", err)
			return
		}
	}

	if key, ok := cacheKeyFor(userID, routeID, hash); ok {
		invalidateCacheKey(ctx, key)
	}
}

func invalidateRouteCache(ctx context.Context, userID, routeID string) {
	if config.Redis == nil {
		return
	}

	rows, err := config.DB.Query(ctx, "SELECT hash FROM short_links WHERE user_id = $1", userID)
	if err != nil {
		log.Printf("Warning: Failed to list links for route cache invalidation: %v", err)
		return
	}
	defer rows.Close()

	keys := []string{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			log.Printf("Warning: Failed to scan hash for route cache invalidation: %v", err)
			continue
		}
		keys = append(keys, memberLinkCacheKey(routeID, hash))
	}
	if err := rows.Err(); err != nil {
		log.Printf("Warning: Failed to read links for route cache invalidation: %v", err)
	}

	deleteCacheKeys(ctx, keys...)
	scheduleCacheKeyDeletion(keys...)
}

func deleteCacheKeys(ctx context.Context, keys ...string) {
	if config.Redis == nil || len(keys) == 0 {
		return
	}

	if err := config.Redis.Del(ctx, keys...).Err(); err != nil {
		log.Printf("Warning: Failed to invalidate cache keys %v: %v", keys, err)
	}
}

func scheduleCacheKeyDeletion(keys ...string) {
	if config.Redis == nil || len(keys) == 0 {
		return
	}

	go func() {
		time.Sleep(cacheRepairDelay)
		deleteCacheKeys(context.Background(), keys...)
	}()
}

const cacheRepairDelay = 3 * time.Second
