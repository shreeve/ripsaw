// Package ripsaw shares the release installer with the command-line updater.
package ripsaw

import _ "embed"

// Installer is fixed at build time. Updates never fetch a script from main.
//
//go:embed install.sh
var Installer string
