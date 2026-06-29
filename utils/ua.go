package utils

import "strings"

func ParseUserAgent(ua string) (string, string) {
	if ua == "" {
		return "Unknown", "Unknown"
	}

	browser := "Other"
	os := "Other"

	uaLower := strings.ToLower(ua)
	if strings.Contains(uaLower, "edg/") || strings.Contains(uaLower, "edge") {
		browser = "Edge"
	} else if strings.Contains(uaLower, "opr/") || strings.Contains(uaLower, "opera") {
		browser = "Opera"
	} else if strings.Contains(uaLower, "chrome") || strings.Contains(uaLower, "crios") {
		browser = "Chrome"
	} else if strings.Contains(uaLower, "firefox") || strings.Contains(uaLower, "fxios") {
		browser = "Firefox"
	} else if strings.Contains(uaLower, "safari") {
		browser = "Safari"
	}

	if strings.Contains(uaLower, "windows") {
		os = "Windows"
	} else if strings.Contains(uaLower, "macintosh") || strings.Contains(uaLower, "mac os x") {
		if strings.Contains(uaLower, "iphone") || strings.Contains(uaLower, "ipad") || strings.Contains(uaLower, "ipod") {
			os = "iOS"
		} else {
			os = "macOS"
		}
	} else if strings.Contains(uaLower, "android") {
		os = "Android"
	} else if strings.Contains(uaLower, "iphone") || strings.Contains(uaLower, "ipad") || strings.Contains(uaLower, "ipod") {
		os = "iOS"
	} else if strings.Contains(uaLower, "linux") {
		os = "Linux"
	}

	return browser, os
}
