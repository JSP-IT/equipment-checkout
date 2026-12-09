// Package api holds the OpenAPI 3.1 description of the versioned API, served at /api/v1/openapi.json.
package api

import _ "embed"

// OpenAPI is the OpenAPI document of /api/v1.
//
//go:embed openapi.json
var OpenAPI []byte
