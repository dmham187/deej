package util

import (
	"fmt"
	"io/ioutil"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"go.uber.org/zap"
)

// WriteFileAtomic writes to a temporary file in the target's directory and renames it over the target,
// so readers never see a half-written file
func WriteFileAtomic(path string, data []byte) error {
	tmp, err := ioutil.TempFile(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}

	tmpName := tmp.Name()

	cleanup := func(cause error) error {
		tmp.Close()
		os.Remove(tmpName)
		return cause
	}

	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("write temp file: %w", err))
	}

	if err := tmp.Sync(); err != nil {
		return cleanup(fmt.Errorf("sync temp file: %w", err))
	}

	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp file: %w", err)
	}

	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("replace %s: %w", path, err)
	}

	return nil
}

// OpenURL opens an http(s) URL in the user's default browser. Unlike OpenExternal it doesn't go through a
// shell, so characters like ? and & in the URL are safe
func OpenURL(logger *zap.SugaredLogger, url string) error {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("refusing to open %q: not an http(s) URL", url)
	}

	var command *exec.Cmd

	if runtime.GOOS == "windows" {
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	} else {
		command = exec.Command("xdg-open", url)
	}

	if err := command.Start(); err != nil {
		logger.Warnw("Failed to open the browser", "error", err)
		return fmt.Errorf("start browser: %w", err)
	}

	// don't leave a zombie behind
	go command.Wait()

	return nil
}
