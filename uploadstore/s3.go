package uploadstore

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// s3Store keeps uploads in an S3-compatible bucket and links to them through
// the bucket's public address (S3_PUBLIC_URL), so images are served by the
// storage provider rather than by this server.
type s3Store struct {
	client    *minio.Client
	bucket    string
	publicURL string
}

func newS3FromEnv() (*s3Store, error) {
	get := func(key string) string { return strings.TrimSpace(os.Getenv(key)) }

	cfg := s3Config{
		endpoint:  get("S3_ENDPOINT"),
		region:    get("S3_REGION"),
		bucket:    get("S3_BUCKET"),
		accessKey: get("S3_ACCESS_KEY_ID"),
		secretKey: get("S3_SECRET_ACCESS_KEY"),
		publicURL: get("S3_PUBLIC_URL"),
	}

	return newS3Store(cfg)
}

type s3Config struct {
	endpoint  string
	region    string
	bucket    string
	accessKey string
	secretKey string
	publicURL string
}

func newS3Store(cfg s3Config) (*s3Store, error) {
	missing := []string{}
	for key, value := range map[string]string{
		"S3_ENDPOINT":          cfg.endpoint,
		"S3_BUCKET":            cfg.bucket,
		"S3_ACCESS_KEY_ID":     cfg.accessKey,
		"S3_SECRET_ACCESS_KEY": cfg.secretKey,
		"S3_PUBLIC_URL":        cfg.publicURL,
	} {
		if value == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("UPLOAD_STORAGE=s3 needs %s", strings.Join(missing, ", "))
	}

	host, secure, err := parseEndpoint(cfg.endpoint)
	if err != nil {
		return nil, err
	}

	if u, err := url.Parse(cfg.publicURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("S3_PUBLIC_URL=%q: must be an absolute http(s) URL", cfg.publicURL)
	}

	client, err := minio.New(host, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.accessKey, cfg.secretKey, ""),
		Secure: secure,
		Region: cfg.region,
	})
	if err != nil {
		return nil, fmt.Errorf("S3 client: %w", err)
	}

	return &s3Store{client: client, bucket: cfg.bucket, publicURL: cfg.publicURL}, nil
}

// parseEndpoint accepts the endpoint with or without a scheme. A bare host is
// assumed to be HTTPS; http:// is only for a local MinIO.
func parseEndpoint(raw string) (string, bool, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}

	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false, fmt.Errorf("S3_ENDPOINT=%q: not a valid host", raw)
	}
	if u.Path != "" && u.Path != "/" {
		return "", false, fmt.Errorf("S3_ENDPOINT=%q: give the host only; the bucket goes in S3_BUCKET", raw)
	}

	switch u.Scheme {
	case "https":
		return u.Host, true, nil
	case "http":
		return u.Host, false, nil
	}
	return "", false, fmt.Errorf("S3_ENDPOINT=%q: scheme must be http or https", raw)
}

func (s *s3Store) Save(ctx context.Context, name string, body io.Reader, size int64) error {
	_, err := s.client.PutObject(ctx, s.bucket, keyPrefix+cleanName(name), body, size, minio.PutObjectOptions{
		ContentType: contentTypeFor(name),
		// Names are random and never reused, so the object at a URL never
		// changes and can be cached indefinitely.
		CacheControl: "public, max-age=31536000, immutable",
	})
	return err
}

func (s *s3Store) Delete(ctx context.Context, name string) error {
	err := s.client.RemoveObject(ctx, s.bucket, keyPrefix+cleanName(name), minio.RemoveObjectOptions{})
	if err != nil && minio.ToErrorResponse(err).Code != "NoSuchKey" {
		return err
	}
	return nil
}

func (s *s3Store) URL(name string) string {
	return joinURL(s.publicURL, keyPrefix+cleanName(name))
}

func (s *s3Store) ListOlderThan(ctx context.Context, cutoff time.Time) ([]string, error) {
	names := []string{}
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: keyPrefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		if !obj.LastModified.Before(cutoff) {
			continue
		}
		name := strings.TrimPrefix(obj.Key, keyPrefix)
		if name == "" || strings.Contains(name, "/") {
			continue
		}
		names = append(names, name)
	}
	return names, nil
}

func (s *s3Store) LocalDir() (string, bool) {
	return "", false
}
