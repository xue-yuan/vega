package uploadstore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := &localStore{dir: dir, baseURL: "https://api.example.com/"}
	ctx := context.Background()

	if err := store.Save(ctx, "abc.png", strings.NewReader("img"), 3); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "abc.png"))
	if err != nil || string(got) != "img" {
		t.Fatalf("Expected the file on disk, got %q (%v)", got, err)
	}

	if url := store.URL("abc.png"); url != "https://api.example.com/uploads/abc.png" {
		t.Errorf("Unexpected URL %q", url)
	}

	if err := store.Save(ctx, "abc.png", strings.NewReader("other"), 5); err == nil {
		t.Error("Expected Save to refuse to overwrite an existing upload")
	}

	if err := store.Delete(ctx, "abc.png"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := store.Delete(ctx, "abc.png"); err != nil {
		t.Errorf("Deleting a missing file should not be an error, got %v", err)
	}
}

func TestLocalStoreNeverLeavesItsDirectory(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "uploads")
	store := &localStore{dir: dir}
	ctx := context.Background()

	if err := store.Save(ctx, "../escape.png", strings.NewReader("x"), 1); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if _, err := os.Stat(filepath.Join(parent, "escape.png")); !os.IsNotExist(err) {
		t.Error("A name with a directory part must not write outside the store")
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.png")); err != nil {
		t.Errorf("Expected the file inside the store, got %v", err)
	}
}

func TestLocalStoreListsOnlyOldFiles(t *testing.T) {
	dir := t.TempDir()
	store := &localStore{dir: dir}
	ctx := context.Background()

	for _, name := range []string{"old.png", "new.png"} {
		if err := store.Save(ctx, name, strings.NewReader("x"), 1); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "old.png"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	names, err := store.ListOlderThan(ctx, time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0] != "old.png" {
		t.Errorf("Expected only old.png, got %v", names)
	}

	missing := &localStore{dir: filepath.Join(dir, "does-not-exist")}
	if names, err := missing.ListOlderThan(ctx, time.Now()); err != nil || len(names) != 0 {
		t.Errorf("A missing directory should list as empty, got %v (%v)", names, err)
	}
}

func TestS3URLKeepsTheJanitorSuffix(t *testing.T) {
	store := &s3Store{publicURL: "https://img.example.com/"}

	// sweepTrackedOrphans matches og_image LIKE '%/uploads/' || filename.
	if url := store.URL("abc.webp"); url != "https://img.example.com/uploads/abc.webp" {
		t.Errorf("Unexpected URL %q", url)
	}
}

func TestNewS3StoreValidatesConfig(t *testing.T) {
	valid := s3Config{
		endpoint:  "account.r2.cloudflarestorage.com",
		region:    "auto",
		bucket:    "vega",
		accessKey: "key",
		secretKey: "secret",
		publicURL: "https://img.example.com",
	}

	if _, err := newS3Store(valid); err != nil {
		t.Fatalf("Expected a valid config to build a store, got %v", err)
	}

	missing := valid
	missing.bucket, missing.secretKey = "", ""
	_, err := newS3Store(missing)
	if err == nil || !strings.Contains(err.Error(), "S3_BUCKET, S3_SECRET_ACCESS_KEY") {
		t.Errorf("Expected both missing settings to be named, got %v", err)
	}

	badPublic := valid
	badPublic.publicURL = "img.example.com"
	if _, err := newS3Store(badPublic); err == nil {
		t.Error("Expected a public URL without a scheme to be rejected")
	}
}

func TestParseEndpoint(t *testing.T) {
	tests := []struct {
		raw     string
		host    string
		secure  bool
		wantErr bool
	}{
		{raw: "account.r2.cloudflarestorage.com", host: "account.r2.cloudflarestorage.com", secure: true},
		{raw: "https://s3.us-east-1.amazonaws.com", host: "s3.us-east-1.amazonaws.com", secure: true},
		{raw: "http://localhost:9000", host: "localhost:9000", secure: false},
		{raw: "https://account.r2.cloudflarestorage.com/vega", wantErr: true},
		{raw: "ftp://example.com", wantErr: true},
	}

	for _, tt := range tests {
		host, secure, err := parseEndpoint(tt.raw)
		if tt.wantErr {
			if err == nil {
				t.Errorf("%s: expected an error", tt.raw)
			}
			continue
		}
		if err != nil || host != tt.host || secure != tt.secure {
			t.Errorf("%s: got (%q, %v, %v), want (%q, %v)", tt.raw, host, secure, err, tt.host, tt.secure)
		}
	}
}

func TestContentTypeFor(t *testing.T) {
	for name, want := range map[string]string{
		"a.png": "image/png", "a.JPG": "image/jpeg", "a.jpeg": "image/jpeg",
		"a.gif": "image/gif", "a.webp": "image/webp", "a.bin": "application/octet-stream",
	} {
		if got := contentTypeFor(name); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

func TestInitRejectsUnknownStorage(t *testing.T) {
	t.Cleanup(SetForTesting(nil))

	t.Setenv("UPLOAD_STORAGE", "dropbox")
	if err := Init(); err == nil {
		t.Error("Expected an unknown UPLOAD_STORAGE to be rejected")
	}

	t.Setenv("UPLOAD_STORAGE", "s3")
	t.Setenv("S3_ENDPOINT", "")
	if err := Init(); err == nil {
		t.Error("Expected UPLOAD_STORAGE=s3 without settings to be rejected")
	}

	t.Setenv("UPLOAD_STORAGE", "")
	t.Setenv("UPLOADS_DIR", "/srv/uploads")
	if err := Init(); err != nil {
		t.Fatalf("Expected the default to be local storage, got %v", err)
	}
	if dir, ok := Current().LocalDir(); !ok || dir != "/srv/uploads" {
		t.Errorf("Expected local storage at /srv/uploads, got %q (%v)", dir, ok)
	}
}
