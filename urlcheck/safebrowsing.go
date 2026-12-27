// Package urlcheck screens user-supplied destinations against Google Safe
// Browsing. It is optional: with no API key configured every URL comes back
// clean, so a deployment that has not set one behaves exactly as before.
package urlcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	defaultEndpoint = "https://safebrowsing.googleapis.com/v4/threatMatches:find"
	lookupTimeout   = 3 * time.Second

	// The API accepts up to 500 entries per request; a link create never comes
	// close, so one round-trip covers every destination on the link.
	maxEntriesPerRequest = 500
)

var threatTypes = []string{
	"MALWARE",
	"SOCIAL_ENGINEERING",
	"UNWANTED_SOFTWARE",
	"POTENTIALLY_HARMFUL_APPLICATION",
}

// Client talks to the Safe Browsing lookup API. The zero value is unusable;
// build one with New.
type Client struct {
	APIKey   string
	Endpoint string
	HTTP     *http.Client
}

// New returns a client from the environment, or nil when SAFE_BROWSING_API_KEY
// is unset. A nil *Client is a working no-op, so callers never need a branch.
func New() *Client {
	key := strings.TrimSpace(os.Getenv("SAFE_BROWSING_API_KEY"))
	if key == "" {
		return nil
	}

	endpoint := strings.TrimSpace(os.Getenv("SAFE_BROWSING_ENDPOINT"))
	if endpoint == "" {
		endpoint = defaultEndpoint
	}

	return &Client{
		APIKey:   key,
		Endpoint: endpoint,
		HTTP:     &http.Client{Timeout: lookupTimeout},
	}
}

// Enabled reports whether screening will actually contact the API.
func (c *Client) Enabled() bool { return c != nil && c.APIKey != "" }

type threatEntry struct {
	URL string `json:"url"`
}

type lookupRequest struct {
	Client struct {
		ClientID      string `json:"clientId"`
		ClientVersion string `json:"clientVersion"`
	} `json:"client"`
	ThreatInfo struct {
		ThreatTypes      []string      `json:"threatTypes"`
		PlatformTypes    []string      `json:"platformTypes"`
		ThreatEntryTypes []string      `json:"threatEntryTypes"`
		ThreatEntries    []threatEntry `json:"threatEntries"`
	} `json:"threatInfo"`
}

type lookupResponse struct {
	Matches []struct {
		ThreatType string      `json:"threatType"`
		Threat     threatEntry `json:"threat"`
	} `json:"matches"`
}

// Screen returns the threat type for each flagged URL, keyed by the URL as it
// was passed in. A clean set of URLs yields an empty map.
//
// A transport or API failure returns an error and no verdicts. Callers decide
// the policy: the link controllers fail open, because a Safe Browsing outage
// should not stop people from creating links.
func (c *Client) Screen(ctx context.Context, urls []string) (map[string]string, error) {
	if !c.Enabled() || len(urls) == 0 {
		return nil, nil
	}

	entries := make([]threatEntry, 0, len(urls))
	seen := make(map[string]struct{}, len(urls))
	for _, u := range urls {
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		entries = append(entries, threatEntry{URL: u})
		if len(entries) == maxEntriesPerRequest {
			break
		}
	}
	if len(entries) == 0 {
		return nil, nil
	}

	var req lookupRequest
	req.Client.ClientID = "vega"
	req.Client.ClientVersion = "1.0.0"
	req.ThreatInfo.ThreatTypes = threatTypes
	req.ThreatInfo.PlatformTypes = []string{"ANY_PLATFORM"}
	req.ThreatInfo.ThreatEntryTypes = []string{"URL"}
	req.ThreatInfo.ThreatEntries = entries

	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?key="+c.APIKey, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: lookupTimeout}
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("safe browsing returned status %d", resp.StatusCode)
	}

	var parsed lookupResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}

	verdicts := map[string]string{}
	for _, m := range parsed.Matches {
		verdicts[m.Threat.URL] = m.ThreatType
	}

	return verdicts, nil
}

// ScreenOrLogOpen runs Screen and swallows transport errors, returning no
// verdicts. It is the fail-open path used on the link write endpoints.
func (c *Client) ScreenOrLogOpen(ctx context.Context, urls []string) map[string]string {
	verdicts, err := c.Screen(ctx, urls)
	if err != nil {
		log.Printf("Warning: Safe Browsing lookup failed, allowing %d destination(s): %v", len(urls), err)
		return nil
	}
	return verdicts
}
