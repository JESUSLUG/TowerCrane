// Package e2e tests TowerCrane from a merge to what changes in AWS (Floci).
// See README.md.
package e2e

import "embed"

// Scenarios are the repositories of the tests: the code of a Lambda
// (scenarios/lambda) and one folder of manifests for each scenario.
//
//go:embed all:scenarios
var Scenarios embed.FS
