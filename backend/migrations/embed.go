package migrations

import "embed"

// Files embeds versioned SQL migrations into the binary.
//
//go:embed *.sql
var Files embed.FS
