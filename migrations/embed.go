// Package migrations carries the goose SQL files inside the binary, so the
// server applies its schema without needing this directory on disk at runtime.
// That matters on hosts that ship only the compiled binary (serverless
// platforms, distroless containers) and frees the server from having to be
// started from the repo root.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
