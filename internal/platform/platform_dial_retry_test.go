package platform

import (
	"path/filepath"
	"testing"
)

func TestPlatformDialRetryPersistence(t *testing.T) {
	dir := t.TempDir()
	InitPlatformDialRetry(dir)

	// Defaults to true for any platform.
	if !IsPlatformDialRetryEnabled("plat-1") {
		t.Fatal("expected dial retry to default to true")
	}
	if err := SetPlatformDialRetryEnabled("plat-1", false); err != nil {
		t.Fatalf("SetPlatformDialRetryEnabled(false): %v", err)
	}
	if IsPlatformDialRetryEnabled("plat-1") {
		t.Fatal("expected dial retry to be false after disabling")
	}

	// Reload from disk and verify persistence.
	InitPlatformDialRetry(filepath.Clean(dir))
	if IsPlatformDialRetryEnabled("plat-1") {
		t.Fatal("expected disabled dial retry state to persist across reload")
	}
	if err := SetPlatformDialRetryEnabled("plat-1", true); err != nil {
		t.Fatalf("SetPlatformDialRetryEnabled(true): %v", err)
	}
	if !IsPlatformDialRetryEnabled("plat-1") {
		t.Fatal("expected dial retry to be true after re-enabling")
	}
}
