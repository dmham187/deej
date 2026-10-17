package deej

import (
	"bytes"
	"errors"
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/spf13/viper"
)

// persistence of the calibration (ADR-0007): a separate calibration.yaml next to config.yaml

const (
	calibrationFilepath = "calibration.yaml"
	calibrationBackup   = calibrationFilepath + ".bak"

	calibrationFileVersion = 1

	calibrationFileHeader = "# deej slider calibration. Written by the \"Calibrate sliders\" tray entry, hand-editing is fine.\n" +
		"# raw_0 / raw_50 / raw_100: the raw value (0..1023) a slider reports at 0%, 50% and 100% (before invert_sliders).\n" +
		"# Sliders are numbered from 0. Sliders without an entry use the default linear mapping.\n"

	// editors and atomic renames emit several events for one change
	calibrationWatchDebounce = 100 * time.Millisecond
)

// parseCalibration decodes the contents of a calibration file. A syntax error or an unknown file version
// fails as a whole. Individual sliders with invalid values are dropped and described in the returned
// skipped list, the remaining ones are kept. The file is read with viper (which deej uses for config.yaml anyway)
func parseCalibration(data []byte) (cal *Calibration, skipped []string, err error) {
	v := viper.New()
	v.SetConfigType(configType)

	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		return nil, nil, fmt.Errorf("parse calibration file: %w", err)
	}

	if version := v.GetInt("version"); version > calibrationFileVersion {
		return nil, nil, fmt.Errorf("calibration file version %d is newer than the supported version %d",
			version, calibrationFileVersion)
	}

	cal = &Calibration{SliderCount: v.GetInt("slider_count"), Sliders: map[int]SliderCalibration{}}

	entries := v.GetStringMap("sliders")

	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	for _, key := range keys {
		idx, convErr := strconv.Atoi(key)
		if convErr != nil || idx < 0 {
			skipped = append(skipped, fmt.Sprintf("sliders entry %q: the slider number must be 0 or greater", key))
			continue
		}

		sc, entryErr := sliderCalibrationFromEntry(entries[key])
		if entryErr == nil {
			entryErr = sc.Validate()
		}

		if entryErr != nil {
			skipped = append(skipped, fmt.Sprintf("sliders entry %d: %v", idx, entryErr))
			continue
		}

		cal.Sliders[idx] = sc
	}

	return cal, skipped, nil
}

// sliderCalibrationFromEntry reads the three raw values out of a decoded yaml mapping
func sliderCalibrationFromEntry(entry interface{}) (SliderCalibration, error) {
	fields, ok := entry.(map[string]interface{})
	if !ok {
		return SliderCalibration{}, errors.New("expected raw_0, raw_50 and raw_100")
	}

	var values [3]int

	for i, name := range []string{"raw_0", "raw_50", "raw_100"} {
		value, err := intFromYAML(fields[name])
		if err != nil {
			return SliderCalibration{}, fmt.Errorf("%s: %v", name, err)
		}

		values[i] = value
	}

	return SliderCalibration{Raw0: values[0], Raw50: values[1], Raw100: values[2]}, nil
}

func intFromYAML(value interface{}) (int, error) {
	switch typed := value.(type) {
	case nil:
		return 0, errors.New("missing")
	case int:
		return typed, nil
	case int64:
		return int(typed), nil
	case float64:
		if typed == float64(int(typed)) {
			return int(typed), nil
		}
	}

	return 0, fmt.Errorf("%v is not a whole number", value)
}

// marshalCalibration encodes a (valid) calibration for writing to disk. The format is simple enough to
// write by hand, which keeps the output stable and free of yaml quirks
func marshalCalibration(cal *Calibration) ([]byte, error) {
	if err := cal.Validate(); err != nil {
		return nil, err
	}

	var out bytes.Buffer

	out.WriteString(calibrationFileHeader)
	fmt.Fprintf(&out, "version: %d\n", calibrationFileVersion)

	if cal == nil || len(cal.Sliders) == 0 {
		out.WriteString("sliders: {}\n")
		return out.Bytes(), nil
	}

	fmt.Fprintf(&out, "slider_count: %d\n", cal.SliderCount)
	out.WriteString("sliders:\n")

	for _, idx := range cal.sortedIndices() {
		sc := cal.Sliders[idx]
		fmt.Fprintf(&out, "  %d:\n    raw_0: %d\n    raw_50: %d\n    raw_100: %d\n", idx, sc.Raw0, sc.Raw50, sc.Raw100)
	}

	return out.Bytes(), nil
}

// writeFileAtomic writes to a temporary file in the target's directory and renames it over the target,
// so readers never see a half-written file
func writeFileAtomic(path string, data []byte) error {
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

// saveCalibrationFile validates and atomically writes the calibration
func saveCalibrationFile(path string, cal *Calibration) error {
	data, err := marshalCalibration(cal)
	if err != nil {
		return err
	}

	return writeFileAtomic(path, data)
}

// loadCalibrationFile reads a calibration file. A missing file is not an error, it yields an empty calibration
func loadCalibrationFile(path string) (cal *Calibration, skipped []string, err error) {
	data, err := ioutil.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}

		return nil, nil, fmt.Errorf("read calibration file: %w", err)
	}

	return parseCalibration(data)
}

// watchCalibrationFile calls onChange (debounced) whenever the file is created, written, replaced or removed.
// The directory is watched rather than the file, because the file may not exist yet and is replaced by renames.
// Closing stop ends the watch
func watchCalibrationFile(path string, stop <-chan struct{}, onChange func()) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("create watcher: %w", err)
	}

	dir := filepath.Dir(path)
	if err := watcher.Add(dir); err != nil {
		watcher.Close()
		return fmt.Errorf("watch %s: %w", dir, err)
	}

	target := filepath.Base(path)

	go func() {
		defer watcher.Close()

		var pending <-chan time.Time

		for {
			select {
			case <-stop:
				return

			case event, ok := <-watcher.Events:
				if !ok {
					return
				}

				if filepath.Base(event.Name) == target {
					pending = time.After(calibrationWatchDebounce)
				}

			case _, ok := <-watcher.Errors:
				if !ok {
					return
				}

			case <-pending:
				pending = nil
				onChange()
			}
		}
	}()

	return nil
}

var errNoCalibrationFile = errors.New("no calibration file")

// backupCalibrationFile moves the calibration file to calibration.yaml.bak, replacing an older backup
func backupCalibrationFile(path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return errNoCalibrationFile
	}

	backup := filepath.Join(filepath.Dir(path), calibrationBackup)

	// os.Rename doesn't replace existing files on every platform, so clear the old backup first
	os.Remove(backup)

	if err := os.Rename(path, backup); err != nil {
		return fmt.Errorf("move calibration file to backup: %w", err)
	}

	return nil
}
