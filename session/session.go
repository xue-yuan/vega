package session

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"vega-backend/config"
)

var ErrRevocationUnavailable = errors.New("token revocation requires Redis")

func revokedTokenKey(tokenID string) string {
	return fmt.Sprintf("jwt:revoked:%s", tokenID)
}

func Revoke(ctx context.Context, tokenID string, expiresAt time.Time) error {
	if config.Redis == nil {
		return ErrRevocationUnavailable
	}
	if tokenID == "" {
		return errors.New("token has no ID to revoke")
	}

	ttl := time.Until(expiresAt)
	if ttl <= 0 {
		return nil
	}

	return config.Redis.Set(ctx, revokedTokenKey(tokenID), "1", ttl).Err()
}

func IsRevoked(ctx context.Context, tokenID string) bool {
	if config.Redis == nil || tokenID == "" {
		return false
	}

	exists, err := config.Redis.Exists(ctx, revokedTokenKey(tokenID)).Result()
	if err != nil {
		log.Printf("Warning: Failed to check token revocation for %s: %v", tokenID, err)
		return false
	}

	return exists > 0
}
