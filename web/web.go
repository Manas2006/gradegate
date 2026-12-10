// Package web holds the dashboard served at the gateway's root.
package web

import _ "embed"

// Index is the single-page dashboard.
//
//go:embed index.html
var Index []byte
