package webui

import "io/fs"

// DistFS holds the compiled Svelte bundle once Phase 5 adds the build step and
// a //go:embed dist/* directive here. It is nil today so this package compiles
// without node_modules or a dist directory.
var DistFS fs.FS
