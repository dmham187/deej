package util

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func TestWriteFileAtomicReplacesAndLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	if err := WriteFileAtomic(path, []byte("first")); err != nil {
		t.Fatal(err)
	}

	if err := WriteFileAtomic(path, []byte("second, longer than the first")); err != nil {
		t.Fatal(err)
	}

	got, err := ioutil.ReadFile(path)
	if err != nil || string(got) != "second, longer than the first" {
		t.Fatalf("got %q, %v", got, err)
	}

	entries, _ := ioutil.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temporary files left behind: %v", entries)
	}
}

func TestWriteFileAtomicFailureKeepsTheOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	if err := ioutil.WriteFile(path, []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}

	// the target is a directory now, so the final rename can't succeed
	blocked := filepath.Join(dir, "blocked")
	if err := os.Mkdir(blocked, 0755); err != nil {
		t.Fatal(err)
	}

	if err := WriteFileAtomic(blocked, []byte("data")); err == nil {
		t.Fatal("expected an error")
	}

	got, _ := ioutil.ReadFile(path)
	if string(got) != "original" {
		t.Errorf("an unrelated file changed: %q", got)
	}

	entries, _ := ioutil.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("temporary files left behind: %v", entries)
	}

	if err := WriteFileAtomic(filepath.Join(dir, "missing", "x.yaml"), []byte("data")); err == nil {
		t.Error("expected an error for a missing directory")
	}
}

func TestOpenURLOnlyOpensWebAddresses(t *testing.T) {
	logger := zap.NewNop().Sugar()

	for _, url := range []string{"file:///C:/Windows/System32/calc.exe", "calc.exe", "javascript:alert(1)", "-flag", ""} {
		if err := OpenURL(logger, url); err == nil {
			t.Errorf("%q must not be opened", url)
		}
	}
}
