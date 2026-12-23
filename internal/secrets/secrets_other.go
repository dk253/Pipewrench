//go:build !windows && !(darwin && cgo)

package secrets

// On platforms without a supported credential store (or darwin built without
// cgo, e.g. some CI cross-compiles) secrets live in memory only.
func newPlatformBackend() backend { return newMemoryBackend() }
