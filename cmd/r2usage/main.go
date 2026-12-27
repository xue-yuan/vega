// Command r2usage reports this month's Cloudflare R2 usage against the free
// tier: bytes stored, Class A operations (writes and listings) and Class B
// operations (reads).
//
// The numbers come from Cloudflare's GraphQL Analytics API, the same data the
// dashboard shows. S3 credentials cannot see them: the S3 API can list objects
// and add up their sizes, but it has no view of operation counts, and every
// listing it makes is itself a Class A operation.
//
//	CLOUDFLARE_ACCOUNT_ID=... CLOUDFLARE_API_TOKEN=... go run ./cmd/r2usage
//
// The token needs only the "Account Analytics: Read" permission. Both values
// are also read from .env.
//
// The free tier is counted across the whole account, so that is the default
// scope; -bucket narrows it to one bucket. With -fail-at the command exits 2
// once any figure reaches that fraction of its allowance, so a scheduled job
// can alert on it.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Free-tier allowances per calendar month, from
// https://developers.cloudflare.com/r2/pricing/. Storage is billed in
// GB-months; decimal gigabytes are the smaller reading, so the report errs
// towards warning early.
const (
	freeStorageBytes = 10 * 1000 * 1000 * 1000
	freeClassA       = 1_000_000
	freeClassB       = 10_000_000
)

// Operation classes, also from the pricing page. DeleteObject, DeleteBucket and
// AbortMultipartUpload are free and deliberately absent.
var (
	classAOps = setOf("ListBuckets", "PutBucket", "ListObjects", "PutObject", "CopyObject",
		"CompleteMultipartUpload", "CreateMultipartUpload", "LifecycleStorageTierTransition",
		"ListMultipartUploads", "UploadPart", "UploadPartCopy", "ListParts",
		"PutBucketEncryption", "PutBucketCors", "PutBucketLifecycleConfiguration")
	classBOps = setOf("HeadBucket", "HeadObject", "GetObject", "UsageSummary",
		"GetBucketEncryption", "GetBucketLocation", "GetBucketCors", "GetBucketLifecycleConfiguration")
	freeOps = setOf("DeleteObject", "DeleteBucket", "AbortMultipartUpload")
)

var graphqlEndpoint = "https://api.cloudflare.com/client/v4/graphql"

// Storage is sampled per bucket, so it is grouped by bucket and the newest
// sample of each is summed; grouping by time alone would take the largest
// bucket's size rather than the total.
const usageQuery = `query R2Usage($accountTag: string!, $start: Time!, $end: Time!, $bucket: string) {
  viewer {
    accounts(filter: {accountTag: $accountTag}) {
      operations: r2OperationsAdaptiveGroups(
        limit: 10000
        filter: {datetime_geq: $start, datetime_leq: $end, bucketName: $bucket}
      ) {
        sum { requests }
        dimensions { actionType }
      }
      storage: r2StorageAdaptiveGroups(
        limit: 10000
        filter: {datetime_geq: $start, datetime_leq: $end, bucketName: $bucket}
        orderBy: [datetime_DESC]
      ) {
        max { payloadSize metadataSize objectCount }
        dimensions { bucketName datetime }
      }
    }
  }
}`

type usage struct {
	StorageBytes int64
	Objects      int64
	ClassA       int64
	ClassB       int64
	// Unclassified holds operation types missing from the lists above, so a
	// new billable operation shows up instead of being silently dropped.
	Unclassified map[string]int64
}

type graphqlResponse struct {
	Data struct {
		Viewer struct {
			Accounts []struct {
				Operations []struct {
					Sum struct {
						Requests int64 `json:"requests"`
					} `json:"sum"`
					Dimensions struct {
						ActionType string `json:"actionType"`
					} `json:"dimensions"`
				} `json:"operations"`
				Storage []struct {
					Max struct {
						PayloadSize  int64 `json:"payloadSize"`
						MetadataSize int64 `json:"metadataSize"`
						ObjectCount  int64 `json:"objectCount"`
					} `json:"max"`
					Dimensions struct {
						BucketName string `json:"bucketName"`
					} `json:"dimensions"`
				} `json:"storage"`
			} `json:"accounts"`
		} `json:"viewer"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func main() {
	_ = godotenv.Load()

	bucket := flag.String("bucket", "", "report a single bucket instead of the whole account")
	failAt := flag.Float64("fail-at", 0, "exit 2 when any figure reaches this fraction of the free tier (e.g. 0.8); 0 disables")
	flag.Parse()

	accountID := strings.TrimSpace(os.Getenv("CLOUDFLARE_ACCOUNT_ID"))
	token := strings.TrimSpace(os.Getenv("CLOUDFLARE_API_TOKEN"))
	if accountID == "" || token == "" {
		fmt.Fprintln(os.Stderr, "r2usage: set CLOUDFLARE_ACCOUNT_ID and CLOUDFLARE_API_TOKEN (Account Analytics: Read)")
		os.Exit(1)
	}

	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	u, err := fetchUsage(ctx, http.DefaultClient, token, accountID, *bucket, start, now)
	if err != nil {
		fmt.Fprintln(os.Stderr, "r2usage:", err)
		os.Exit(1)
	}

	scope := "all buckets"
	if *bucket != "" {
		scope = "bucket " + *bucket
	}
	fmt.Printf("R2 usage %s to %s UTC (%s)\n", start.Format("2006-01-02"), now.Format("2006-01-02 15:04"), scope)

	if over := report(os.Stdout, u, *failAt); over {
		os.Exit(2)
	}
}

func fetchUsage(ctx context.Context, client *http.Client, token, accountID, bucket string, start, end time.Time) (usage, error) {
	vars := map[string]any{
		"accountTag": accountID,
		"start":      start.Format(time.RFC3339),
		"end":        end.Format(time.RFC3339),
	}
	// Left out rather than sent as null: an absent filter field means "every
	// bucket", which is the account-wide figure the free tier is measured on.
	if bucket != "" {
		vars["bucket"] = bucket
	}

	body, err := json.Marshal(map[string]any{"query": usageQuery, "variables": vars})
	if err != nil {
		return usage{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, graphqlEndpoint, bytes.NewReader(body))
	if err != nil {
		return usage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return usage{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return usage{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return usage{}, fmt.Errorf("analytics API returned %s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}

	var parsed graphqlResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return usage{}, fmt.Errorf("decoding analytics response: %w", err)
	}
	if len(parsed.Errors) > 0 {
		msgs := make([]string, len(parsed.Errors))
		for i, e := range parsed.Errors {
			msgs[i] = e.Message
		}
		return usage{}, errors.New("analytics API: " + strings.Join(msgs, "; "))
	}

	accounts := parsed.Data.Viewer.Accounts
	if len(accounts) == 0 {
		return usage{}, errors.New("analytics API returned no account; check CLOUDFLARE_ACCOUNT_ID and the token's account access")
	}

	u := usage{Unclassified: map[string]int64{}}
	for _, op := range accounts[0].Operations {
		switch t := op.Dimensions.ActionType; {
		case classAOps[t]:
			u.ClassA += op.Sum.Requests
		case classBOps[t]:
			u.ClassB += op.Sum.Requests
		case freeOps[t]:
		default:
			u.Unclassified[t] += op.Sum.Requests
		}
	}

	// Rows arrive newest first, so the first row seen for a bucket is its
	// current size.
	seen := map[string]bool{}
	for _, s := range accounts[0].Storage {
		if seen[s.Dimensions.BucketName] {
			continue
		}
		seen[s.Dimensions.BucketName] = true
		u.StorageBytes += s.Max.PayloadSize + s.Max.MetadataSize
		u.Objects += s.Max.ObjectCount
	}

	return u, nil
}

// report prints the usage table and returns whether any figure reached failAt
// of its free allowance (never, when failAt is 0).
func report(w io.Writer, u usage, failAt float64) bool {
	rows := []struct {
		name       string
		used, free int64
		format     func(int64) string
	}{
		{"Storage", u.StorageBytes, freeStorageBytes, formatBytes},
		{"Class A", u.ClassA, freeClassA, formatCount},
		{"Class B", u.ClassB, freeClassB, formatCount},
	}

	over := false
	for _, r := range rows {
		frac := float64(r.used) / float64(r.free)
		mark := ""
		if failAt > 0 && frac >= failAt {
			over = true
			mark = "  <-- over threshold"
		}
		fmt.Fprintf(w, "  %-8s %12s of %-12s %6.2f%%%s\n", r.name, r.format(r.used), r.format(r.free), frac*100, mark)
	}
	fmt.Fprintf(w, "  %-8s %12s\n", "Objects", formatCount(u.Objects))

	if len(u.Unclassified) > 0 {
		names := make([]string, 0, len(u.Unclassified))
		for name := range u.Unclassified {
			names = append(names, name)
		}
		sort.Strings(names)
		fmt.Fprintln(w, "  Operations not counted above (check the pricing page):")
		for _, name := range names {
			fmt.Fprintf(w, "    %s: %s\n", name, formatCount(u.Unclassified[name]))
		}
	}

	return over
}

func formatBytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}

func formatCount(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}
