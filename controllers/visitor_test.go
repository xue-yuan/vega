package controllers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestIsBotUserAgent(t *testing.T) {
	bots := []string{
		"facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)",
		"Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)",
		"Twitterbot/1.0",
		"Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)",
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)",
		"WhatsApp/2.19.81 A",
		"TelegramBot (like TwitterBot)",
		"Mozilla/5.0 (compatible; Bingbot/2.0; +http://www.bing.com/bingbot.htm)",
		"curl/8.4.0",
		"python-requests/2.31.0",
		"Go-http-client/2.0",
		"Mozilla/5.0 (X11; Linux x86_64) HeadlessChrome/120.0.0.0",
		"",
	}

	for _, ua := range bots {
		if !isBotUserAgent(ua) {
			t.Errorf("Expected %q to be treated as a bot", ua)
		}
	}
}

func TestIsBotUserAgentAllowsRealBrowsers(t *testing.T) {
	humans := []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:121.0) Gecko/20100101 Firefox/121.0",
		// CUBOT is a phone brand; a bare "bot" substring match would break it.
		"Mozilla/5.0 (Linux; Android 12; CUBOT NOTE 20) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/108.0.0.0 Mobile Safari/537.36",
	}

	for _, ua := range humans {
		if isBotUserAgent(ua) {
			t.Errorf("Expected %q to be treated as a human visitor", ua)
		}
	}
}

func TestIsAutomatedVisitDetectsSpeculativeFetches(t *testing.T) {
	const humanUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36"

	cases := []struct {
		name    string
		headers map[string]string
		want    bool
	}{
		{"plain visit", nil, false},
		{"chrome prefetch", map[string]string{"Purpose": "prefetch"}, true},
		{"speculation rules prerender", map[string]string{"Sec-Purpose": "prefetch;prerender"}, true},
		{"safari purpose", map[string]string{"X-Purpose": "preview"}, false},
		{"firefox prefetch", map[string]string{"X-Moz": "prefetch"}, true},
		{"prerender", map[string]string{"Sec-Prerender": "prerender"}, true},
	}

	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		if isAutomatedVisit(c) {
			return c.SendString("automated")
		}
		return c.SendString("human")
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("User-Agent", humanUA)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}

			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}

			want := "human"
			if tc.want {
				want = "automated"
			}

			body := make([]byte, 16)
			n, _ := resp.Body.Read(body)
			if got := string(body[:n]); got != want {
				t.Errorf("Expected %q, got %q", want, got)
			}
		})
	}
}
