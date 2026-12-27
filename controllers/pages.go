package controllers

import (
	"bytes"
	"embed"
	"html/template"
	"log"

	"vega/models"

	"github.com/gofiber/fiber/v3"
)

// The pages the redirect server renders itself, embedded so a deployment is
// still a single binary and so nothing on the redirect path reaches out to a
// third-party CDN for styling.
//
//go:embed pages/*.html pages/page.css
var pagesFS embed.FS

var (
	pageCSS    = mustReadPageAsset("pages/page.css")
	pageTmpl   = template.Must(template.ParseFS(pagesFS, "pages/*.html"))
	iconAlert  = template.HTML(`<svg xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" aria-hidden="true"><path stroke-linecap="round" stroke-linejoin="round" d="M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-3L13.732 4c-.77-1.333-2.694-1.333-3.464 0L3.34 16c-.77 1.333.192 3 1.732 3z" /></svg>`)
	iconBroken = template.HTML(`<svg xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" aria-hidden="true"><path stroke-linecap="round" stroke-linejoin="round" d="M13.19 8.688a4.5 4.5 0 0 1 1.242 7.244l-4.5 4.5a4.5 4.5 0 0 1-6.364-6.364l1.757-1.757m13.35-.622 1.757-1.757a4.5 4.5 0 0 0-6.364-6.364l-4.5 4.5a4.5 4.5 0 0 0 1.242 7.244" /></svg>`)
)

func mustReadPageAsset(name string) template.CSS {
	data, err := pagesFS.ReadFile(name)
	if err != nil {
		panic("controllers: missing embedded page asset " + name + ": " + err.Error())
	}
	return template.CSS(data)
}

// noticePage is a terminal page shown instead of following a link.
type noticePage struct {
	Status  int
	Code    string
	Title   string
	Heading string
	Message string
	Tone    string
	Icon    template.HTML
	CSS     template.CSS
}

var (
	notFoundPage = noticePage{
		Status:  fiber.StatusNotFound,
		Code:    "404",
		Title:   "Link Not Found",
		Heading: "Short Link Not Found",
		Message: "This link doesn't exist or may have been removed. Double-check the URL and try again.",
		Tone:    "danger",
		Icon:    iconBroken,
	}

	expiredPage = noticePage{
		Status:  fiber.StatusGone,
		Title:   "Link Expired",
		Heading: "This Link Has Expired",
		Message: "The creator set an expiration limit on this URL, and it is no longer available.",
		Tone:    "danger",
		Icon:    iconAlert,
	}

	burnedPage = noticePage{
		Status:  fiber.StatusGone,
		Title:   "Link Burned",
		Heading: "This Link Has Been Burned",
		Message: "This was a one-time use link, and it has already been accessed and burned.",
		Tone:    "warning",
		Icon:    iconAlert,
	}
)

func renderNotice(c fiber.Ctx, page noticePage) error {
	page.CSS = pageCSS

	var buf bytes.Buffer
	if err := pageTmpl.ExecuteTemplate(&buf, "notice.html", page); err != nil {
		// Templates are embedded and exercised by tests, so this is a bug rather
		// than a runtime condition. Still, a visitor should get a status code.
		log.Printf("Failed to render %q notice page: %v", page.Title, err)
		return c.SendStatus(page.Status)
	}

	c.Set("Content-Type", "text/html; charset=utf-8")
	return c.Status(page.Status).Send(buf.Bytes())
}

// interstitialPage forwards a visitor while still serving OG metadata.
type interstitialPage struct {
	Title       string
	Description string
	Image       string
	RequestURL  string
	Target      string
}

func renderInterstitial(c fiber.Ctx, link models.ShortLink, target string) error {
	page := interstitialPage{
		Title:      derefString(link.OGTitle),
		RequestURL: c.BaseURL() + c.OriginalURL(),
		Target:     target,
	}
	page.Description = derefString(link.OGDescription)
	page.Image = derefString(link.OGImage)

	var buf bytes.Buffer
	if err := pageTmpl.ExecuteTemplate(&buf, "interstitial.html", page); err != nil {
		log.Printf("Failed to render OG interstitial for link %d: %v", link.ID, err)
		// The visitor still wants the destination; fall back to a plain redirect
		// and lose only the preview card.
		return c.Redirect().Status(fiber.StatusFound).To(target)
	}

	c.Set("Content-Type", "text/html; charset=utf-8")
	return c.Send(buf.Bytes())
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
