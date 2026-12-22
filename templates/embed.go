// Package templates holds the files carbon creates.
package templates

import "embed"

// NginxSite is the site config carbon nginx fills in.
//
//go:embed nginx/site.conf
var NginxSite string

// CarbonTOML is the example carbon.toml.
//
//go:embed carbon.toml
var CarbonTOML string

// Server is the repo carbon new server creates (all: keeps the dot files).
//
//go:embed all:server
var Server embed.FS
