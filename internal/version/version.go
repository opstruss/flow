// Package version holds the version of opstruss-flow and of the catalog in
// the same tree, and the version of opstruss-flow.yaml that it reads.
package version

import "fmt"

// Version is the version of this build and of the catalog next to it. Each
// manifest of the catalog gives the same version when it calls the binary,
// and a test keeps the two equal. A release sets it to the version of its
// tag, and the commit after it to the next version with -dev.
const Version = "0.0.1-dev"

// Config is the version of opstruss-flow.yaml that this build reads.
const Config = 1

// Check refuses a call from a catalog of another version, since the
// manifests and the binary of one tag are made for each other.
func Check(catalog string) error {
	if catalog == Version {
		return nil
	}
	return fmt.Errorf("the catalog of OpsTruss Flow is %s and opstruss-flow is %s; "+
		"install opstruss-flow %s, or run opstruss-flow upgrade in the workspace, which writes the catalog of %s",
		catalog, Version, catalog, Version)
}
