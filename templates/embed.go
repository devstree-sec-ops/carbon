// Package templates holds the nginx site template used by carbon nginx.
package templates

import _ "embed"

//go:embed nginx/site.conf
var NginxSite string
