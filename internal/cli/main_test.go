package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain runs the package under a temporary HOME, so the developer's global
// git configuration (for example init.defaultBranch) never decides a test.
func TestMain(m *testing.M) {
	// Go derives its module and build caches from HOME. Pin them to the
	// developer's existing caches before HOME moves.
	pinGoCachesBeforeHomeIsolation()
	testHome, err := os.MkdirTemp("", "dev-trust-cli-test-home-*")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("HOME", testHome); err != nil {
		panic(err)
	}
	if err := os.Setenv("USERPROFILE", testHome); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(testHome)
	if devTrustBinaryPath != "" {
		_ = os.RemoveAll(filepath.Dir(devTrustBinaryPath))
	}
	os.Exit(code)
}

// pinGoCachesBeforeHomeIsolation keeps explicit GOPATH/GOCACHE values and
// otherwise records Go's HOME-derived defaults as explicit values, so swapping
// HOME for a temporary directory does not empty the caches.
func pinGoCachesBeforeHomeIsolation() {
	if home, err := os.UserHomeDir(); err == nil && os.Getenv("GOPATH") == "" {
		if err := os.Setenv("GOPATH", filepath.Join(home, "go")); err != nil {
			panic(err)
		}
	}
	if os.Getenv("GOCACHE") == "" {
		if cache, err := os.UserCacheDir(); err == nil {
			if err := os.Setenv("GOCACHE", filepath.Join(cache, "go-build")); err != nil {
				panic(err)
			}
		}
	}
}
