// Package version hält die Versionsnummer des Fahrtenschreibers.
package version

// Version folgt semver und wird bei jedem Release hochgezählt. Ein Bau kann sie mit
// -ldflags "-X github.com/oepnvnet/server/internal/version.Version=…" überschreiben.
var Version = "0.15.14"
