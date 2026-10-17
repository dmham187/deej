package util

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExecutableDir(t *testing.T) {
	dir, err := ExecutableDir()
	if err != nil {
		t.Fatalf("ExecutableDir: %v", err)
	}

	if !filepath.IsAbs(dir) {
		t.Errorf("expected an absolute path, got %q", dir)
	}

	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Errorf("expected %q to be an existing directory (err: %v)", dir, err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Skipf("os.Executable unavailable: %v", err)
	}

	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	if want := filepath.Dir(exe); dir != want {
		t.Errorf("ExecutableDir() = %q, want %q", dir, want)
	}
}
