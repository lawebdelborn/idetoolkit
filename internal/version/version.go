// Package version exposes a single compile-time constant identifying this
// build of IdealistaToolkit. It is read by the updater (to compare against
// the latest GitHub Release) and surfaced to the user in the footer / About
// dialog of the UI.
//
// Versioning scheme (owner decision, 2026-05-30): plain ISO date
// `YYYY-MM-DD`. Lexicographic comparison sorts correctly without parsing,
// which is why we picked it over SemVer. If you cut more than one build on
// the same day, append `.N` (e.g. "2026-05-30.2") — the comparison still
// works because shorter strings sort before longer ones with the same
// prefix.
package version

// Version is the build identifier. Bump this every time a release is cut
// and the GitHub Release tag must match this string exactly.
const Version = "2026-12-03"
