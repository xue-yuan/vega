package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fakeAnalytics(t *testing.T, response string, gotVars *map[string]any) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Expected the bearer token to be sent, got %q", got)
		}
		var req struct {
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("Request body is not JSON: %v", err)
		}
		if gotVars != nil {
			*gotVars = req.Variables
		}
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)

	old := graphqlEndpoint
	graphqlEndpoint = srv.URL
	t.Cleanup(func() { graphqlEndpoint = old })
}

func TestFetchUsageClassifiesOperationsAndSumsBuckets(t *testing.T) {
	var vars map[string]any
	fakeAnalytics(t, `{"data":{"viewer":{"accounts":[{
		"operations":[
			{"sum":{"requests":120},"dimensions":{"actionType":"PutObject"}},
			{"sum":{"requests":3},"dimensions":{"actionType":"ListObjects"}},
			{"sum":{"requests":5000},"dimensions":{"actionType":"GetObject"}},
			{"sum":{"requests":40},"dimensions":{"actionType":"HeadObject"}},
			{"sum":{"requests":9},"dimensions":{"actionType":"DeleteObject"}},
			{"sum":{"requests":2},"dimensions":{"actionType":"BrandNewOperation"}}
		],
		"storage":[
			{"max":{"payloadSize":3000,"metadataSize":100,"objectCount":7},"dimensions":{"bucketName":"a"}},
			{"max":{"payloadSize":500,"metadataSize":0,"objectCount":2},"dimensions":{"bucketName":"b"}},
			{"max":{"payloadSize":1,"metadataSize":0,"objectCount":1},"dimensions":{"bucketName":"a"}}
		]
	}]}},"errors":null}`, &vars)

	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	u, err := fetchUsage(context.Background(), http.DefaultClient, "test-token", "acct", "", start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	if u.ClassA != 123 {
		t.Errorf("Class A: expected 123 (PutObject + ListObjects), got %d", u.ClassA)
	}
	if u.ClassB != 5040 {
		t.Errorf("Class B: expected 5040 (GetObject + HeadObject), got %d", u.ClassB)
	}
	if got := u.Unclassified["BrandNewOperation"]; got != 2 || len(u.Unclassified) != 1 {
		t.Errorf("Expected only the unknown operation reported as unclassified, got %v", u.Unclassified)
	}
	// Newest sample per bucket: a = 3000+100, b = 500; the older "a" row is ignored.
	if u.StorageBytes != 3600 || u.Objects != 9 {
		t.Errorf("Storage: expected 3600 bytes in 9 objects, got %d bytes in %d", u.StorageBytes, u.Objects)
	}

	if _, ok := vars["bucket"]; ok {
		t.Error("An account-wide query must leave the bucket filter out, not send it as null")
	}
	if vars["accountTag"] != "acct" || vars["start"] != "2026-12-01T00:00:00Z" {
		t.Errorf("Unexpected variables: %v", vars)
	}
}

func TestFetchUsageSendsBucketFilter(t *testing.T) {
	var vars map[string]any
	fakeAnalytics(t, `{"data":{"viewer":{"accounts":[{"operations":[],"storage":[]}]}}}`, &vars)

	if _, err := fetchUsage(context.Background(), http.DefaultClient, "test-token", "acct", "vega-uploads", time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if vars["bucket"] != "vega-uploads" {
		t.Errorf("Expected the bucket filter to be sent, got %v", vars["bucket"])
	}
}

func TestFetchUsageSurfacesErrors(t *testing.T) {
	cases := map[string]string{
		"GraphQL error": `{"data":null,"errors":[{"message":"not authorized for that account"}]}`,
		"no account":    `{"data":{"viewer":{"accounts":[]}}}`,
	}
	for name, response := range cases {
		t.Run(name, func(t *testing.T) {
			fakeAnalytics(t, response, nil)
			if _, err := fetchUsage(context.Background(), http.DefaultClient, "test-token", "acct", "", time.Now(), time.Now()); err == nil {
				t.Error("Expected an error")
			}
		})
	}
}

func TestReportThreshold(t *testing.T) {
	var out strings.Builder
	u := usage{StorageBytes: 1_500_000_000, ClassA: 850_000, ClassB: 10}

	if !report(&out, u, 0.8) {
		t.Error("Class A at 85% must trip a 0.8 threshold")
	}
	if !strings.Contains(out.String(), "1.50 GB") || !strings.Contains(out.String(), "850,000 of 1,000,000") {
		t.Errorf("Unexpected report:\n%s", out.String())
	}

	out.Reset()
	if report(&out, u, 0) {
		t.Error("A zero threshold must never fail")
	}
	if report(&out, u, 0.9) {
		t.Error("Nothing is at 90%, so a 0.9 threshold must pass")
	}
}

func TestFormatters(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1.00 kB", 10_000_000_000: "10.00 GB"} {
		if got := formatBytes(n); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 10_000_000: "10,000,000"} {
		if got := formatCount(n); got != want {
			t.Errorf("formatCount(%d) = %q, want %q", n, got, want)
		}
	}
}
