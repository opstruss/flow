// Package flow is the catalog of OpsTruss Flow: the component delivery, and
// the plugins that it runs. The binary carries it, so that a workspace gets
// the one that was made for it.
package flow

import "embed"

// Catalog holds the files of the catalog, by their paths in the repository.
//
//go:embed opstruss.catalog.yaml components plugins
var Catalog embed.FS
