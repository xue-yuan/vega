package controllers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"vega/models"

	"github.com/gofiber/fiber/v3"
)

func TestGetDeviceType(t *testing.T) {
	tests := []struct {
		ua       string
		expected string
	}{
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 14_0 like Mac OS X) AppleWebKit/605.1.15", "ios"},
		{"Mozilla/5.0 (Linux; Android 11; Pixel 5) AppleWebKit/537.36", "android"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36", "desktop"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36", "desktop"},
	}

	for _, tc := range tests {
		result := getDeviceType(tc.ua)
		if result != tc.expected {
			t.Errorf("For UA %q: expected %q, got %q", tc.ua, tc.expected, result)
		}
	}
}

func TestDetermineRedirectTarget(t *testing.T) {
	t.Setenv("ALLOW_GEO_OVERRIDE", "true")

	app := fiber.New()

	strPtr := func(s string) *string { return &s }

	linkNormal := models.ShortLink{OriginalURL: "https://google.com"}

	linkDevice := models.ShortLink{
		OriginalURL: "https://google.com",
		IOSURL:      strPtr("https://apple.com"),
		AndroidURL:  strPtr("https://play.google.com"),
		DesktopURL:  strPtr("https://desktop.com"),
	}

	linkGeo := models.ShortLink{
		OriginalURL:   "https://google.com",
		IsGeoTargeted: true,
		GeoRules: []models.GeoRule{
			{CountryCode: "US", URL: "https://google.com/us"},
			{CountryCode: "TW", URL: "https://google.com/tw"},
		},
	}

	linkAB := models.ShortLink{
		OriginalURL: "https://google.com",
		IsABTest:    true,
		ABDestinations: []models.ABDestination{
			{URL: "https://variantA.com", Weight: 100},
		},
	}

	app.Get("/test-normal", func(c fiber.Ctx) error {
		return c.SendString(determineRedirectTarget(c, linkNormal).URL)
	})

	app.Get("/test-device", func(c fiber.Ctx) error {
		return c.SendString(determineRedirectTarget(c, linkDevice).URL)
	})

	app.Get("/test-geo", func(c fiber.Ctx) error {
		return c.SendString(determineRedirectTarget(c, linkGeo).URL)
	})

	app.Get("/test-ab", func(c fiber.Ctx) error {
		return c.SendString(determineRedirectTarget(c, linkAB).URL)
	})

	t.Run("Normal Redirection", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/test-normal", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://google.com" {
			t.Errorf("Expected https://google.com, got %q", target)
		}
	})

	t.Run("Device-based iOS Redirection", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/test-device", nil)
		req.Header.Set("User-Agent", "iPhone")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://apple.com" {
			t.Errorf("Expected https://apple.com, got %q", target)
		}
	})

	t.Run("Device-based Android Redirection", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/test-device", nil)
		req.Header.Set("User-Agent", "Android phone")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://play.google.com" {
			t.Errorf("Expected https://play.google.com, got %q", target)
		}
	})

	t.Run("Geo-based Query Redirection", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/test-geo?country=tw", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://google.com/tw" {
			t.Errorf("Expected https://google.com/tw, got %q", target)
		}
	})

	t.Run("Geo-based X-Mock-Country Redirection", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/test-geo", nil)
		req.Header.Set("X-Mock-Country", "US")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://google.com/us" {
			t.Errorf("Expected https://google.com/us, got %q", target)
		}
	})

	t.Run("Geo-based fallback", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/test-geo", nil)
		req.Header.Set("X-Mock-Country", "FR")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://google.com" {
			t.Errorf("Expected https://google.com, got %q", target)
		}
	})

	t.Run("Geo override ignored unless explicitly enabled", func(t *testing.T) {
		t.Setenv("ALLOW_GEO_OVERRIDE", "")

		req := httptest.NewRequest(http.MethodGet, "/test-geo?country=tw", nil)
		req.Header.Set("X-Mock-Country", "US")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://google.com" {
			t.Errorf("Expected client-supplied country to be ignored, got %q", target)
		}
	})

	t.Run("Geo-based CF-IPCountry Redirection", func(t *testing.T) {
		t.Setenv("ALLOW_GEO_OVERRIDE", "")

		req := httptest.NewRequest(http.MethodGet, "/test-geo", nil)
		req.Header.Set("CF-IPCountry", "TW")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://google.com/tw" {
			t.Errorf("Expected https://google.com/tw, got %q", target)
		}
	})

	t.Run("Geo header is configurable", func(t *testing.T) {
		t.Setenv("ALLOW_GEO_OVERRIDE", "")
		t.Setenv("COUNTRY_HEADER", "X-Vercel-IP-Country")

		req := httptest.NewRequest(http.MethodGet, "/test-geo", nil)
		req.Header.Set("X-Vercel-IP-Country", "US")
		// The default header must stop being trusted once another is configured,
		// or a client could pick its own country by sending CF-IPCountry.
		req.Header.Set("CF-IPCountry", "TW")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		if target := string(body); target != "https://google.com/us" {
			t.Errorf("Expected https://google.com/us, got %q", target)
		}
	})

	t.Run("A/B Redirection", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/test-ab", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		target := string(body)
		if target != "https://variantA.com" {
			t.Errorf("Expected https://variantA.com, got %q", target)
		}
	})
}
