package models

import "time"

type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	RouteID   *string   `json:"route_id"`
	CreatedAt time.Time `json:"created_at"`
}

type ABDestination struct {
	ID     int    `json:"id"`
	LinkID int    `json:"link_id"`
	URL    string `json:"url"`
	Weight int    `json:"weight"`
}

type GeoRule struct {
	ID          int    `json:"id"`
	LinkID      int    `json:"link_id"`
	CountryCode string `json:"country_code"`
	URL         string `json:"url"`
}

type ShortLink struct {
	ID             int             `json:"id"`
	OriginalURL    string          `json:"original_url"`
	Hash           string          `json:"hash"`
	UserID         *string         `json:"user_id,omitempty"`
	PasswordHash   *string         `json:"-"`            // Never output password hash
	HasPassword    bool            `json:"has_password"` // Computed helper for frontend
	OGTitle        *string         `json:"og_title,omitempty"`
	OGDescription  *string         `json:"og_description,omitempty"`
	OGImage        *string         `json:"og_image,omitempty"`
	ExpiresAt      *time.Time      `json:"expires_at,omitempty"`
	IsOneTime      bool            `json:"is_one_time"`
	IsActive       bool            `json:"is_active"`
	FallbackURL    *string         `json:"fallback_url,omitempty"`
	IsABTest       bool            `json:"is_ab_test"`
	ABDestinations []ABDestination `json:"ab_destinations,omitempty"`
	IOSURL         *string         `json:"ios_url,omitempty"`
	AndroidURL     *string         `json:"android_url,omitempty"`
	DesktopURL     *string         `json:"desktop_url,omitempty"`
	IsGeoTargeted  bool            `json:"is_geo_targeted"`
	GeoRules       []GeoRule       `json:"geo_rules,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

type ClickLog struct {
	ID        int       `json:"id"`
	LinkID    int       `json:"link_id"`
	ClickedAt time.Time `json:"clicked_at"`
	Browser   string    `json:"browser"`
	OS        string    `json:"os"`
	Referrer  string    `json:"referrer"`
}

type GoogleAuthRequest struct {
	Credential string `json:"credential" validate:"required"`
}

type AuthResponse struct {
	Token string `json:"token"`
	User  User   `json:"user"`
}

type CreateLinkRequest struct {
	OriginalURL    string          `json:"original_url" validate:"required,url"`
	CustomHash     *string         `json:"custom_hash,omitempty"`
	Password       *string         `json:"password,omitempty"`
	OGTitle        *string         `json:"og_title,omitempty"`
	OGDescription  *string         `json:"og_description,omitempty"`
	OGImage        *string         `json:"og_image,omitempty"`
	ExpiresAt      *time.Time      `json:"expires_at,omitempty"`
	IsOneTime      bool            `json:"is_one_time"`
	FallbackURL    *string         `json:"fallback_url,omitempty"`
	IsABTest       bool            `json:"is_ab_test"`
	ABDestinations []ABDestination `json:"ab_destinations,omitempty"`
	IOSURL         *string         `json:"ios_url,omitempty"`
	AndroidURL     *string         `json:"android_url,omitempty"`
	DesktopURL     *string         `json:"desktop_url,omitempty"`
	IsGeoTargeted  bool            `json:"is_geo_targeted"`
	GeoRules       []GeoRule       `json:"geo_rules,omitempty"`
}

type UpdateLinkRequest struct {
	Password        *string         `json:"password,omitempty"`       // If provided, updates password
	ClearPassword   bool            `json:"clear_password,omitempty"` // If true, removes password
	OGTitle         *string         `json:"og_title,omitempty"`
	OGDescription   *string         `json:"og_description,omitempty"`
	OGImage         *string         `json:"og_image,omitempty"`
	ExpiresAt       *time.Time      `json:"expires_at,omitempty"`       // Set new expiration date
	ClearExpiration bool            `json:"clear_expiration,omitempty"` // Make link permanent
	IsOneTime       *bool           `json:"is_one_time,omitempty"`      // Toggle one-time link
	FallbackURL     *string         `json:"fallback_url,omitempty"`     // Update fallback URL
	IsABTest        *bool           `json:"is_ab_test,omitempty"`       // Toggle A/B testing
	ABDestinations  []ABDestination `json:"ab_destinations,omitempty"`  // Update A/B destinations
	IOSURL          *string         `json:"ios_url,omitempty"`          // Update iOS destination
	AndroidURL      *string         `json:"android_url,omitempty"`      // Update Android destination
	DesktopURL      *string         `json:"desktop_url,omitempty"`      // Update Desktop destination
	IsGeoTargeted   *bool           `json:"is_geo_targeted,omitempty"`  // Toggle Geo-targeting
	GeoRules        []GeoRule       `json:"geo_rules,omitempty"`        // Update Geo rules
}

type VerifyPasswordRequest struct {
	Password string `json:"password" validate:"required"`
}

type UpdateProfileRequest struct {
	RouteID string `json:"route_id" validate:"required"`
}

type ClickTrendData struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

type DistributionData struct {
	Name  string `json:"name"`
	Value int    `json:"value"`
}

type LinkAnalyticsResponse struct {
	TotalClicks int                `json:"total_clicks"`
	ClicksTrend []ClickTrendData   `json:"clicks_trend"`
	Referrers   []DistributionData `json:"referrers"`
	Browsers    []DistributionData `json:"browsers"`
	OSs         []DistributionData `json:"oss"`
}

type PaginatedLinksResponse struct {
	Links []ShortLink `json:"links"`
	Total int         `json:"total"`
	Page  int         `json:"page"`
	Limit int         `json:"limit"`
}
