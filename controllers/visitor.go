package controllers

import (
	"strings"

	"github.com/gofiber/fiber/v3"
)

// A visit that no human initiated: a link-preview crawler unfurling the URL, a
// search engine indexing it, or the browser speculatively prefetching it.
//
// These must not count as a click, and — more importantly — must not burn a
// one-time link. Posting a one-time link to Slack makes Slackbot fetch it for
// the preview card; if that burns the link, the first human to click only ever
// sees the "burned" page.
func isAutomatedVisit(c fiber.Ctx) bool {
	return isSpeculativeFetch(c) || isBotUserAgent(c.Get("User-Agent"))
}

// Browsers announce speculative loads through one of several competing headers
// depending on vendor and era; any of them means the user has not committed to
// visiting yet.
func isSpeculativeFetch(c fiber.Ctx) bool {
	for _, header := range []string{"Purpose", "Sec-Purpose", "X-Purpose", "Sec-Prerender"} {
		value := strings.ToLower(c.Get(header))
		if strings.Contains(value, "prefetch") || strings.Contains(value, "prerender") {
			return true
		}
	}

	// Firefox's older, prefetch-only spelling.
	return strings.Contains(strings.ToLower(c.Get("X-Moz")), "prefetch")
}

// Exact tokens that identify a non-human fetcher. Matched as substrings against
// the lowercased UA.
var botUATokens = []string{
	// Link-preview unfurlers.
	"facebookexternalhit", "facebookcatalog", "slackbot", "slack-imgproxy",
	"twitterbot", "discordbot", "linkedinbot", "telegrambot", "whatsapp",
	"skypeuripreview", "redditbot", "embedly", "quora link preview",
	"pinterest", "vkshare", "tumblr", "nuzzel", "flipboard", "outbrain",
	"snapchat", "bitlybot", "iframely", "opengraph.io",

	// Search and monitoring crawlers.
	"googlebot", "google-inspectiontool", "storebot-google", "bingbot",
	"yandexbot", "duckduckbot", "baiduspider", "applebot", "petalbot",
	"ahrefsbot", "semrushbot", "mj12bot", "dotbot", "uptimerobot",
	"pingdom", "statuscake", "chrome-lighthouse",

	// Scripted clients. A human browser never sends these.
	"curl/", "wget/", "python-requests", "python-urllib", "go-http-client",
	"java/", "okhttp", "axios/", "node-fetch", "got (", "libwww-perl",
	"headlesschrome", "phantomjs", "scrapy",
}

// Generic markers for crawlers not on the list above. A bare "bot" substring is
// not usable here: real device names contain it ("CUBOT NOTE 20"), so only
// spellings that a product name would not produce are matched — "bot" glued to
// a version or a closing delimiter, and the "+http" self-identifying URL that
// well-behaved crawlers carry and browsers never do.
var genericBotMarkers = []string{"bot/", "bot;", "bot)", "crawler", "spider", "+http"}

func isBotUserAgent(ua string) bool {
	if ua == "" {
		// Every mainstream browser sends a UA. An empty one is a script.
		return true
	}

	ua = strings.ToLower(ua)

	for _, token := range botUATokens {
		if strings.Contains(ua, token) {
			return true
		}
	}

	for _, marker := range genericBotMarkers {
		if strings.Contains(ua, marker) {
			return true
		}
	}

	return strings.HasSuffix(ua, "bot")
}
