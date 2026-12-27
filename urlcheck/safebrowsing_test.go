package urlcheck

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNilClientIsAWorkingNoOp(t *testing.T) {
	var c *Client

	if c.Enabled() {
		t.Error("Expected an unconfigured client to be disabled")
	}

	verdicts, err := c.Screen(t.Context(), []string{"https://example.com"})
	if err != nil || len(verdicts) != 0 {
		t.Errorf("Expected a no-op screen, got %v / %v", verdicts, err)
	}
}

func TestNewReturnsNilWithoutAnAPIKey(t *testing.T) {
	t.Setenv("SAFE_BROWSING_API_KEY", "")
	if New() != nil {
		t.Error("Expected no client when the API key is unset")
	}

	t.Setenv("SAFE_BROWSING_API_KEY", "test-key")
	t.Setenv("SAFE_BROWSING_ENDPOINT", "")
	client := New()
	if client == nil || !client.Enabled() {
		t.Fatal("Expected a configured client")
	}
	if client.Endpoint != defaultEndpoint {
		t.Errorf("Expected the default endpoint, got %s", client.Endpoint)
	}
}

func TestScreenReportsThreatsPerURL(t *testing.T) {
	var gotBody lookupRequest

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key := r.URL.Query().Get("key"); key != "test-key" {
			t.Errorf("Expected the API key on the query string, got %q", key)
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Fatalf("Request body was not the expected shape: %v", err)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"matches":[
			{"threatType":"SOCIAL_ENGINEERING","threat":{"url":"https://phish.test"}}
		]}`)
	}))
	defer server.Close()

	client := &Client{APIKey: "test-key", Endpoint: server.URL, HTTP: server.Client()}

	verdicts, err := client.Screen(t.Context(), []string{"https://good.test", "https://phish.test"})
	if err != nil {
		t.Fatalf("Screen failed: %v", err)
	}

	if verdicts["https://phish.test"] != "SOCIAL_ENGINEERING" {
		t.Errorf("Expected the flagged URL to be reported, got %#v", verdicts)
	}
	if _, flagged := verdicts["https://good.test"]; flagged {
		t.Error("Expected the clean URL to be absent from the verdicts")
	}

	if len(gotBody.ThreatInfo.ThreatEntries) != 2 {
		t.Errorf("Expected both URLs to be submitted, got %#v", gotBody.ThreatInfo.ThreatEntries)
	}
}

func TestScreenDeduplicatesAndSkipsEmptyURLs(t *testing.T) {
	var submitted int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body lookupRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		submitted = len(body.ThreatInfo.ThreatEntries)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()

	client := &Client{APIKey: "k", Endpoint: server.URL, HTTP: server.Client()}

	if _, err := client.Screen(t.Context(), []string{"https://a.test", "", "https://a.test", "https://b.test"}); err != nil {
		t.Fatalf("Screen failed: %v", err)
	}
	if submitted != 2 {
		t.Errorf("Expected 2 unique entries to be submitted, got %d", submitted)
	}
}

func TestScreenSurfacesAPIFailuresButScreenOrLogOpenSwallowsThem(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	client := &Client{APIKey: "k", Endpoint: server.URL, HTTP: server.Client()}

	if _, err := client.Screen(t.Context(), []string{"https://a.test"}); err == nil {
		t.Error("Expected an API error to be reported to the caller")
	}

	// The link endpoints must keep working through a Safe Browsing outage.
	if verdicts := client.ScreenOrLogOpen(t.Context(), []string{"https://a.test"}); len(verdicts) != 0 {
		t.Errorf("Expected the fail-open path to return no verdicts, got %#v", verdicts)
	}
}

func TestScreenRequestCarriesEveryThreatType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		for _, want := range threatTypes {
			if !strings.Contains(string(body), want) {
				t.Errorf("Expected %s in the request body", want)
			}
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()

	client := &Client{APIKey: "k", Endpoint: server.URL, HTTP: server.Client()}
	if _, err := client.Screen(t.Context(), []string{"https://a.test"}); err != nil {
		t.Fatal(err)
	}
}
