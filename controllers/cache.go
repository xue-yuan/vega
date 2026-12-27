package controllers

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"vega/config"
)

func anonymousLinkCacheKey(hash string) string {
	return fmt.Sprintf("link:r:%s", hash)
}

func memberLinkCacheKey(routeID, hash string) string {
	return fmt.Sprintf("link:@%s:%s", routeID, hash)
}

func domainLinkCacheKey(domain, hash string) string {
	return fmt.Sprintf("link:d:%s:%s", strings.ToLower(domain), hash)
}

// cacheKeyFor picks the namespace the link is actually served from. A link on a
// custom domain is only reachable through that host, so caching it under the
// owner's route ID would leave the served key stale after a write.
func cacheKeyFor(userID, routeID, domain *string, hash string) (string, bool) {
	if domain != nil && *domain != "" {
		return domainLinkCacheKey(*domain, hash), true
	}
	if userID == nil {
		return anonymousLinkCacheKey(hash), true
	}
	if routeID != nil {
		return memberLinkCacheKey(*routeID, hash), true
	}
	return "", false
}

// linkCacheIdentity is everything cacheKeyFor needs, selected as part of the
// ownership check the write paths already perform. It requires the joins in
// linkCacheIdentityFrom.
const linkCacheIdentity = `l.user_id, u.route_id, d.domain, l.hash`

const linkCacheIdentityFrom = `FROM short_links l
		 LEFT JOIN users u ON u.id = l.user_id
		 LEFT JOIN custom_domains d ON d.id = l.domain_id`

func invalidateCacheKey(ctx context.Context, key string) {
	deleteCacheKeys(ctx, key)
	scheduleCacheKeyDeletion(key)
}

func invalidateLinkCacheByHash(ctx context.Context, userID *string, domain *string, hash string) {
	if config.Redis == nil {
		return
	}

	var routeID *string
	if userID != nil && (domain == nil || *domain == "") {
		if err := config.DB.QueryRow(ctx, "SELECT route_id FROM users WHERE id = $1", *userID).Scan(&routeID); err != nil {
			log.Printf("Warning: Failed to read route ID for cache invalidation: %v", err)
			return
		}
	}

	if key, ok := cacheKeyFor(userID, routeID, domain, hash); ok {
		invalidateCacheKey(ctx, key)
	}
}

// invalidateRouteCacheForUser drops every /@route key the user has, for changes
// that move links between namespaces rather than editing one link.
func invalidateRouteCacheForUser(ctx context.Context, userID string) {
	if config.Redis == nil {
		return
	}

	var routeID *string
	if err := config.DB.QueryRow(ctx, "SELECT route_id FROM users WHERE id = $1", userID).Scan(&routeID); err != nil {
		log.Printf("Warning: Failed to read route ID for cache invalidation: %v", err)
		return
	}
	if routeID == nil {
		return
	}

	invalidateRouteCache(ctx, userID, *routeID)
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
