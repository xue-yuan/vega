package middlewares

import (
	"os"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// TrustedProxyConfig says whose PROXY_HEADER to believe.
//
// Fiber reads the client IP from ProxyHeader only when the connection comes
// from an address in this allowlist; TrustProxy alone trusts nobody, and every
// request then appears to come from the proxy itself — one shared bucket for
// every per-IP rate limit.
//
// TRUSTED_PROXIES lists the proxy addresses or CIDR ranges (for a server behind
// Cloudflare, Cloudflare's published ranges). Left empty, any source is
// trusted, which is right only when the server cannot be reached except
// through the proxy — a serverless platform, or an origin firewalled to it.
// Otherwise a client talking to the origin directly can pick its own IP.
func TrustedProxyConfig() fiber.TrustProxyConfig {
	proxies := []string{}
	for _, entry := range strings.Split(os.Getenv("TRUSTED_PROXIES"), ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			proxies = append(proxies, entry)
		}
	}

	if len(proxies) == 0 {
		proxies = []string{"0.0.0.0/0", "::/0"}
	}

	return fiber.TrustProxyConfig{Proxies: proxies}
}
