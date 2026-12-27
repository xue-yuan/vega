package uploadstore

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultLocalDir   = "./uploads"
	defaultBackendURL = "http://localhost:8000"
)

// localStore writes to a directory the server itself serves at /uploads/*.
// It only works for a single instance with a persistent disk: an image saved
// on one instance 404s on every other, and a rebuilt container loses them all.
type localStore struct {
	dir     string
	baseURL string
}

func newLocalFromEnv() *localStore {
	dir := strings.TrimSpace(os.Getenv("UPLOADS_DIR"))
	if dir == "" {
		dir = defaultLocalDir
	}

	baseURL := strings.TrimSpace(os.Getenv("BACKEND_URL"))
	if baseURL == "" {
		baseURL = defaultBackendURL
	}

	return &localStore{dir: dir, baseURL: baseURL}
}

func (s *localStore) Save(_ context.Context, name string, body io.Reader, _ int64) error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}

	path := filepath.Join(s.dir, cleanName(name))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}

	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}

	if err := f.Close(); err != nil {
		os.Remove(path)
		return err
	}

	return nil
}

func (s *localStore) Delete(_ context.Context, name string) error {
	err := os.Remove(filepath.Join(s.dir, cleanName(name)))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *localStore) URL(name string) string {
	return joinURL(s.baseURL, keyPrefix+cleanName(name))
}

func (s *localStore) ListOlderThan(_ context.Context, cutoff time.Time) ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	names := []string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		names = append(names, entry.Name())
	}

	return names, nil
}

func (s *localStore) LocalDir() (string, bool) {
	return s.dir, true
}
