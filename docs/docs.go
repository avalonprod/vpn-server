// Package docs хранит OpenAPI-спецификацию, вшитую в бинарник.
package docs

import _ "embed"

// OpenAPI — содержимое docs/openapi.yaml.
//
//go:embed openapi.yaml
var OpenAPI []byte
