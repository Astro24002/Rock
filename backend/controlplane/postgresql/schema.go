// Package postgresql embeds the frozen baseline for the offline importer.
package postgresql

import _ "embed"

//go:embed 000071_baseline.up.sql
var Baseline71 string

//go:embed 000072_pipeline_template.up.sql
var Pipeline72 string
