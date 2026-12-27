package controllers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vega/models"

	"github.com/gofiber/fiber/v3"
)

func renderPage(t *testing.T, handler fiber.Handler) (*http.Response, string) {
	t.Helper()

	app := fiber.New()
	app.Get("/", handler)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatal(err)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp, string(body)
}

func TestNoticePagesAreSelfContained(t *testing.T) {
	pages := map[string]struct {
		page       noticePage
		wantStatus int
		wantText   string
	}{
		"not found": {notFoundPage, http.StatusNotFound, "Short Link Not Found"},
		"expired":   {expiredPage, http.StatusGone, "This Link Has Expired"},
		"burned":    {burnedPage, http.StatusGone, "This Link Has Been Burned"},
	}

	for name, tc := range pages {
		t.Run(name, func(t *testing.T) {
			resp, body := renderPage(t, func(c fiber.Ctx) error {
				return renderNotice(c, tc.page)
			})

			if resp.StatusCode != tc.wantStatus {
				t.Errorf("Expected status %d, got %d", tc.wantStatus, resp.StatusCode)
			}
			if !strings.Contains(body, tc.wantText) {
				t.Errorf("Expected the page to contain %q", tc.wantText)
			}

			// The whole point of embedding these: a visitor who cannot reach a
			// CDN must still get a styled page. The only absolute URL allowed is
			// the SVG xmlns, which is an identifier and never fetched.
			for _, fetch := range []string{"<script src", "<link ", "@import", "url(http"} {
				if strings.Contains(body, fetch) {
					t.Errorf("Expected no external references in a notice page, found %q", fetch)
				}
			}
			if !strings.Contains(body, "background: #09090b") {
				t.Error("Expected the embedded stylesheet to be inlined")
			}
		})
	}
}

func TestInterstitialEscapesHostileMetadata(t *testing.T) {
	title := `Pwn" /><script>alert(1)</script>`
	link := models.ShortLink{
		ID:            7,
		OGTitle:       &title,
		OGDescription: strPtr(`</title><img src=x onerror=alert(2)>`),
		OGImage:       strPtr("https://cdn.example/img.png"),
	}

	_, body := renderPage(t, func(c fiber.Ctx) error {
		return renderInterstitial(c, link, "https://example.com/landing?a=1&b=2")
	})

	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Error("OG title was not escaped")
	}
	if strings.Contains(body, "<img src=x") {
		t.Error("OG description was not escaped")
	}
	if !strings.Contains(body, "window.location.replace(") {
		t.Error("Expected the script redirect to be present")
	}
	// Inside the script the target is a JS string literal, so "&" is emitted as
	// the & escape — the same URL once the JS engine parses it. In the
	// href and the meta refresh it is HTML-escaped as &amp; instead. Both are
	// correct for their context, which is the point of using html/template
	// rather than one hand-rolled escaper for every slot.
	if !strings.Contains(body, `window.location.replace("https://example.com/landing?a=1\u0026b=2")`) {
		t.Errorf("Expected a JS-escaped target literal, got:\n%s", body)
	}
	if !strings.Contains(body, `href="https://example.com/landing?a=1&amp;b=2"`) {
		t.Errorf("Expected an HTML-escaped href, got:\n%s", body)
	}
}

func TestInterstitialRefusesNonHTTPTarget(t *testing.T) {
	// Every write path validates the http(s) prefix, so this should be
	// unreachable — but html/template's URL filter is the backstop if one ever
	// slips through.
	link := models.ShortLink{ID: 9, OGTitle: strPtr("x")}

	_, body := renderPage(t, func(c fiber.Ctx) error {
		return renderInterstitial(c, link, "javascript:alert(1)")
	})

	if strings.Contains(body, `href="javascript:alert(1)"`) {
		t.Error("Expected html/template to filter a javascript: href")
	}
}

func TestInterstitialOmitsMissingMetadata(t *testing.T) {
	link := models.ShortLink{ID: 3, OGTitle: strPtr("Just a title")}

	_, body := renderPage(t, func(c fiber.Ctx) error {
		return renderInterstitial(c, link, "https://example.com/")
	})

	if !strings.Contains(body, `<title>Just a title</title>`) {
		t.Error("Expected the OG title to be used as the page title")
	}
	if !strings.Contains(body, `<meta property="og:description" content="">`) {
		t.Error("Expected an empty description rather than a nil dereference")
	}
}
