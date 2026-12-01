// Package schemas embeds the CUE catalog schemas so they ship inside the
// compiled binary. Each supported catalog version has its own subdirectory
// (e.g. draft-02/) holding a single catalog.cue file.
package schemas

import _ "embed"

// Draft01 is the CUE source for the MSF/CMSF draft-01 catalog schema.
//
//go:embed draft-01/catalog.cue
var Draft01 string

// Draft02 is the CUE source for the MSF/CMSF draft-02 catalog schema.
//
//go:embed draft-02/catalog.cue
var Draft02 string

// Schema is one embedded catalog schema.
type Schema struct {
	// Version is the catalog "version" value the schema validates, e.g. "draft-02".
	Version string
	// Source is the CUE source.
	Source string
}

// All returns the embedded schemas, oldest first. The last one is the latest.
func All() []Schema {
	return []Schema{
		{Version: "draft-01", Source: Draft01},
		{Version: "draft-02", Source: Draft02},
	}
}
