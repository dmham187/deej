package deej

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readLog(t *testing.T, dir string) string {
	t.Helper()

	content, err := ioutil.ReadFile(filepath.Join(dir, logFilename))
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}

	return string(content)
}

func TestNewLoggerDevWritesDebugAndInfoWithoutColors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")

	logger, closeLog, err := newLogger(buildTypeDev, dir)
	if err != nil {
		t.Fatalf("newLogger: %v", err)
	}

	logger.Debug("debug record")
	logger.Info("info record")
	logger.Warn("warn record")
	_ = logger.Sync()

	if err := closeLog(); err != nil {
		t.Fatalf("close log: %v", err)
	}

	content := readLog(t, dir)

	for _, want := range []string{"Logging to file", filepath.Join(dir, logFilename), "debug record", "info record", "warn record"} {
		if !strings.Contains(content, want) {
			t.Errorf("log file lacks %q:\n%s", want, content)
		}
	}

	if strings.Contains(content, "\x1b") {
		t.Errorf("log file contains ANSI escape sequences:\n%q", content)
	}

	// the path line must come first
	if first := strings.SplitN(content, "\n", 2)[0]; !strings.Contains(first, "Logging to file") {
		t.Errorf("first line is not the log path line: %q", first)
	}
}

func TestNewLoggerUntypedBehavesLikeDev(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")

	logger, closeLog, err := newLogger(buildTypeNone, dir)
	if err != nil {
		t.Fatalf("newLogger: %v", err)
	}

	logger.Debug("debug record")
	_ = logger.Sync()
	_ = closeLog()

	if content := readLog(t, dir); !strings.Contains(content, "debug record") {
		t.Errorf("untyped build should log debug records:\n%s", content)
	}
}

func TestNewLoggerReleaseWritesInfoOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")

	logger, closeLog, err := newLogger(buildTypeRelease, dir)
	if err != nil {
		t.Fatalf("newLogger: %v", err)
	}

	logger.Debug("debug record")
	logger.Info("info record")
	_ = logger.Sync()
	_ = closeLog()

	content := readLog(t, dir)

	if !strings.Contains(content, "info record") {
		t.Errorf("log file lacks info record:\n%s", content)
	}

	if strings.Contains(content, "debug record") {
		t.Errorf("release log file must not contain debug records:\n%s", content)
	}

	if strings.Contains(content, "\x1b") {
		t.Errorf("log file contains ANSI escape sequences:\n%q", content)
	}
}

func TestNewLoggerTruncatesPerRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")

	for _, msg := range []string{"first run record", "second run record"} {
		logger, closeLog, err := newLogger(buildTypeRelease, dir)
		if err != nil {
			t.Fatalf("newLogger: %v", err)
		}

		logger.Info(msg)
		_ = logger.Sync()
		_ = closeLog()
	}

	content := readLog(t, dir)

	if strings.Contains(content, "first run record") || !strings.Contains(content, "second run record") {
		t.Errorf("log file should only hold the latest run:\n%s", content)
	}
}

func TestNewLoggerFallsBackWhenDirectoryCannotBeCreated(t *testing.T) {
	// a directory below a regular file can never be created
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := ioutil.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatalf("create blocker file: %v", err)
	}

	for _, buildType := range []string{buildTypeNone, buildTypeDev, buildTypeRelease} {
		logger, closeLog, err := newLogger(buildType, filepath.Join(blocker, "logs"))
		if err != nil {
			t.Fatalf("newLogger(%q) must not fail: %v", buildType, err)
		}

		if logger == nil {
			t.Fatalf("newLogger(%q) returned no logger", buildType)
		}

		logger.Info("still works")
		_ = logger.Sync()

		if err := closeLog(); err != nil {
			t.Errorf("close func should be a no-op without a file: %v", err)
		}
	}
}

func TestNewLoggerFallsBackWhenFileCannotBeOpened(t *testing.T) {
	dir := t.TempDir()

	// a directory occupying the log file's name makes opening the file fail
	if err := os.Mkdir(filepath.Join(dir, logFilename), 0700); err != nil {
		t.Fatalf("create blocking directory: %v", err)
	}

	logger, closeLog, err := newLogger(buildTypeRelease, dir)
	if err != nil {
		t.Fatalf("newLogger must not fail: %v", err)
	}

	logger.Info("still works")
	_ = logger.Sync()
	_ = closeLog()
}
