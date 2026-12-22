// Package scripts holds the install scripts. carbon install downloads the latest
// copy from GitHub by default; this embedded copy is used with --source embedded.
package scripts

import "embed"

//go:embed install-*.sh
var FS embed.FS
