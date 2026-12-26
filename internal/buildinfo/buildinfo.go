// Package buildinfo holds the application version and build-time source digest
// without depending on configuration or runtime packages.
package buildinfo

const Version = "0.1.0-alpha.2"

// SourceDigest is supplied by the candidate builder and binds live evidence to source.
var SourceDigest = "development"
