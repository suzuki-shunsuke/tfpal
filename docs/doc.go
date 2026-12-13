// Package docs holds the documents embedded in the tfpal binary, which
// `tfpal docs` lists and outputs so that a coding agent reads the documentation of
// the version it is actually running.
package docs

import (
	"embed"
)

// FS holds the documents. Every document is a Markdown file directly under this
// directory; a subdirectory would have to be added to the pattern.
//
//go:embed *.md
var FS embed.FS
