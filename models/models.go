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

// CustomDomain is a hostname a user has attached to their account. It only
// resolves once VerifiedAt is set, which happens after the DNS TXT challenge
// below is found on VerificationHost.
type CustomDomain struct {
	ID                int        `json:"id"`
	Domain            string     `json:"domain"`
	VerificationToken string     `json:"verification_token"`
	VerificationHost  string     `json:"verification_host"`
	VerifiedAt        *time.Time `json:"verified_at,omitempty"`
	LinkCount         int        `json:"link_count"`
	CreatedAt         time.Time  `json:"created_at"`
}

// Tag is a cross-cutting label; a link can carry several.
type Tag struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	LinkCount int       `json:"link_count"`
	CreatedAt time.Time `json:"created_at"`
}

// Folder is exclusive: a link is in at most one.
type Folder struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	LinkCount int       `json:"link_count"`
	CreatedAt time.Time `json:"created_at"`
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

	// DomainID picks the host this link is served from; nil means the shared
	// /@route/hash namespace. Domain carries the hostname itself so the client
	// can render the full URL without a second lookup.
	DomainID *int    `json:"domain_id,omitempty"`
	Domain   *string `json:"domain,omitempty"`

	FolderID *int  `json:"folder_id,omitempty"`
	Tags     []Tag `json:"tags,omitempty"`

	CreatedAt time.Time `json:"created_at"`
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
	DomainID       *int            `json:"domain_id,omitempty"`
	FolderID       *int            `json:"folder_id,omitempty"`
	TagIDs         []int           `json:"tag_ids,omitempty"`
}

type UpdateLinkRequest struct {
	OriginalURL     *string         `json:"original_url,omitempty"`   // Repoint the link without reissuing it
	IsActive        *bool           `json:"is_active,omitempty"`      // Pause or resume (also un-burns a one-time link)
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

	DomainID    *int  `json:"domain_id,omitempty"`    // Move the link onto a custom domain
	ClearDomain bool  `json:"clear_domain,omitempty"` // Move it back to the /@route namespace
	FolderID    *int  `json:"folder_id,omitempty"`    // File the link
	ClearFolder bool  `json:"clear_folder,omitempty"` // Unfile it
	TagIDs      []int `json:"tag_ids,omitempty"`      // Replaces the whole set; nil leaves tags alone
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
	// TotalClicks is lifetime; every other figure is scoped to WindowDays.
	TotalClicks  int                `json:"total_clicks"`
	WindowClicks int                `json:"window_clicks"`
	WindowDays   int                `json:"window_days"`
	ClicksTrend  []ClickTrendData   `json:"clicks_trend"`
	Referrers    []DistributionData `json:"referrers"`
	Browsers     []DistributionData `json:"browsers"`
	OSs          []DistributionData `json:"oss"`
	Countries    []DistributionData `json:"countries"`
	Devices      []DistributionData `json:"devices"`
	Destinations []DistributionData `json:"destinations"`
}

type TagRequest struct {
	Name  string `json:"name" validate:"required"`
	Color string `json:"color,omitempty"`
}

type FolderRequest struct {
	Name string `json:"name" validate:"required"`
}

type CreateDomainRequest struct {
	Domain string `json:"domain" validate:"required"`
}

type BulkDeleteRequest struct {
	IDs []int `json:"ids" validate:"required"`
}

// ImportRowError reports one CSV row that could not be turned into a link.
// Row is 1-based and counts the header, matching what a spreadsheet shows.
type ImportRowError struct {
	Row     int    `json:"row"`
	URL     string `json:"url,omitempty"`
	Message string `json:"message"`
}

type ImportLinksResponse struct {
	Created int              `json:"created"`
	Skipped int              `json:"skipped"`
	Links   []ShortLink      `json:"links"`
	Errors  []ImportRowError `json:"errors"`
}

// AccountExport is the GDPR portability bundle: everything the account owns,
// in one JSON document.
type AccountExport struct {
	ExportedAt time.Time      `json:"exported_at"`
	User       User           `json:"user"`
	Links      []ShortLink    `json:"links"`
	Tags       []Tag          `json:"tags"`
	Folders    []Folder       `json:"folders"`
	Domains    []CustomDomain `json:"custom_domains"`
	Uploads    []UploadRecord `json:"uploads"`
}

type UploadRecord struct {
	Filename  string    `json:"filename"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

type PaginatedLinksResponse struct {
	Links []ShortLink `json:"links"`
	Total int         `json:"total"`
	Page  int         `json:"page"`
	Limit int         `json:"limit"`
}
