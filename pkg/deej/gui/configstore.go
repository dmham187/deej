package gui

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/ioutil"
	"net/http"
	"os"
	"sync"
)

// apiError is an error that knows how to present itself to the page
type apiError struct {
	Status  int
	Code    string
	Message string
	Fields  []FieldError
}

func (e *apiError) Error() string {
	return e.Code + ": " + e.Message
}

func newAPIError(status int, code string, format string, args ...interface{}) *apiError {
	return &apiError{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// configStore reads and writes config.yaml for the GUI
type configStore struct {
	path string

	// replaces the file atomically (util.WriteFileAtomic)
	writeFile func(path string, data []byte) error

	// announces our own write to the config watcher
	noteSelfWrite func(sum [32]byte)

	// what the connected controller reported, to check controller.pins against (may be nil)
	controller func() ControllerInfo

	// serialises saves
	lock sync.Mutex
}

func backupPath(path string) string {
	return path + ".bak"
}

// revisionOf identifies the contents of the file. The page sends it back when saving, so that a file that
// changed in the meantime isn't overwritten
func revisionOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

func (s *configStore) read() ([]byte, bool, error) {
	data, err := ioutil.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, newAPIError(http.StatusInternalServerError, CodeConfigUnreadable,
			"The config file could not be read: %v", err)
	}

	return data, true, nil
}

// load returns the settings as written in the file, plus the file's revision
func (s *configStore) load() (settings Settings, revision string, exists bool, err error) {
	data, exists, err := s.read()
	if err != nil {
		return Settings{}, "", false, err
	}

	if !exists {
		return DefaultSettings(), revisionOf(nil), false, nil
	}

	doc, err := parseConfigDoc(data)
	if err != nil {
		return Settings{}, revisionOf(data), true, newAPIError(http.StatusUnprocessableEntity, CodeConfigUnreadable,
			"The config file is not valid YAML: %v", err)
	}

	return doc.settings(), revisionOf(data), true, nil
}

// save validates the settings and writes them into the file. baseRevision is the revision the page was
// based on; empty skips the check
func (s *configStore) save(want Settings, baseRevision string) (Settings, string, error) {
	s.lock.Lock()
	defer s.lock.Unlock()

	var controller ControllerInfo
	if s.controller != nil {
		controller = s.controller()
	}

	normalized, problems := want.ValidateFor(controller)
	if len(problems) > 0 {
		return Settings{}, "", &apiError{Status: http.StatusBadRequest, Code: CodeValidationFailed,
			Message: "Some settings are invalid.", Fields: problems}
	}

	data, exists, err := s.read()
	if err != nil {
		return Settings{}, "", err
	}

	if baseRevision != "" && baseRevision != revisionOf(data) {
		return Settings{}, "", newAPIError(http.StatusConflict, CodeConfigChanged,
			"config.yaml was changed by someone else since it was loaded.")
	}

	patched, changed, err := patchConfig(data, normalized)
	if err != nil {
		code := CodeWriteFailed
		status := http.StatusInternalServerError

		if _, parseErr := parseConfigDoc(data); parseErr != nil {
			code = CodeConfigUnreadable
			status = http.StatusUnprocessableEntity
		}

		return Settings{}, "", newAPIError(status, code, "The config file could not be updated: %v", err)
	}

	if !changed {
		return normalized, revisionOf(data), nil
	}

	// keep the user's own file once, before the GUI touches it for the first time
	if exists {
		if _, statErr := os.Stat(backupPath(s.path)); os.IsNotExist(statErr) {
			if err := s.writeFile(backupPath(s.path), data); err != nil {
				return Settings{}, "", newAPIError(http.StatusInternalServerError, CodeWriteFailed,
					"The backup copy could not be written: %v", err)
			}
		}
	}

	// narrow the window in which an editor's write could be lost: look at the file once more right before
	// replacing it. (Replacing a file by renaming can't be made fully atomic against other writers)
	if again, _, readErr := s.read(); readErr != nil || revisionOf(again) != revisionOf(data) {
		return Settings{}, "", newAPIError(http.StatusConflict, CodeConfigChanged,
			"config.yaml was changed by someone else since it was loaded.")
	}

	if s.noteSelfWrite != nil {
		s.noteSelfWrite(sha256.Sum256(patched))
	}

	if err := s.writeFile(s.path, patched); err != nil {
		return Settings{}, "", newAPIError(http.StatusInternalServerError, CodeWriteFailed,
			"The config file could not be written: %v", err)
	}

	return normalized, revisionOf(patched), nil
}
