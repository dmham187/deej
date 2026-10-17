package deej

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func tempCalibrationPath(t *testing.T) string {
	t.Helper()

	dir, err := ioutil.TempDir("", "deej-calibration")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { os.RemoveAll(dir) })

	return filepath.Join(dir, calibrationFilepath)
}

func TestCalibrationFileRoundTrip(t *testing.T) {
	original := &Calibration{SliderCount: 5, Sliders: map[int]SliderCalibration{
		0: {Raw0: 12, Raw50: 508, Raw100: 1010},
		3: {Raw0: 1012, Raw50: 530, Raw100: 9},
	}}

	path := tempCalibrationPath(t)

	if err := saveCalibrationFile(path, original); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, skipped, err := loadCalibrationFile(path)
	if err != nil || len(skipped) != 0 {
		t.Fatalf("load: err = %v, skipped = %v", err, skipped)
	}

	if !reflect.DeepEqual(loaded, original) {
		t.Errorf("loaded %+v, want %+v", loaded, original)
	}

	// the save leaves no temp files behind
	files, _ := ioutil.ReadDir(filepath.Dir(path))
	if len(files) != 1 {
		t.Errorf("expected only the calibration file, got %d files", len(files))
	}
}

func TestSaveRefusesInvalidCalibrationAndKeepsTheOldFile(t *testing.T) {
	path := tempCalibrationPath(t)

	good := &Calibration{SliderCount: 1, Sliders: map[int]SliderCalibration{0: {12, 508, 1010}}}
	if err := saveCalibrationFile(path, good); err != nil {
		t.Fatal(err)
	}

	before, _ := ioutil.ReadFile(path)

	bad := &Calibration{Sliders: map[int]SliderCalibration{0: {500, 510, 520}}}
	if err := saveCalibrationFile(path, bad); err == nil {
		t.Fatal("expected an error")
	}

	after, _ := ioutil.ReadFile(path)
	if string(before) != string(after) {
		t.Error("the existing file was modified by a failed save")
	}
}

func TestLoadMissingFileIsNotAnError(t *testing.T) {
	cal, skipped, err := loadCalibrationFile(tempCalibrationPath(t))
	if cal != nil || skipped != nil || err != nil {
		t.Errorf("got %+v, %v, %v", cal, skipped, err)
	}
}

func TestParseCalibration(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		wantSliders map[int]SliderCalibration
		wantSkipped int
		wantErr     string
	}{
		{
			name: "hand written with comments",
			input: "# my calibration\nversion: 1\nsliders:\n  0: {raw_0: 12, raw_50: 508, raw_100: 1010}  # first\n" +
				"  2:\n    raw_0: 1000\n    raw_50: 500\n    raw_100: 20\n",
			wantSliders: map[int]SliderCalibration{0: {12, 508, 1010}, 2: {1000, 500, 20}},
		},
		{
			name:        "no version is treated as the current one",
			input:       "sliders:\n  1: {raw_0: 12, raw_50: 508, raw_100: 1010}\n",
			wantSliders: map[int]SliderCalibration{1: {12, 508, 1010}},
		},
		{
			name:        "empty file",
			input:       "",
			wantSliders: map[int]SliderCalibration{},
		},
		{
			name:        "empty sliders",
			input:       "version: 1\nsliders: {}\n",
			wantSliders: map[int]SliderCalibration{},
		},
		{
			name: "invalid sliders are dropped, valid ones kept",
			input: "sliders:\n  0: {raw_0: 12, raw_50: 508, raw_100: 1010}\n  1: {raw_0: 500, raw_50: 505, raw_100: 510}\n" +
				"  2: {raw_0: 12, raw_50: 508}\n  3: {raw_0: 12, raw_50: abc, raw_100: 1010}\n  -1: {raw_0: 12, raw_50: 508, raw_100: 1010}\n" +
				"  x: {raw_0: 12, raw_50: 508, raw_100: 1010}\n  4: nope\n",
			wantSliders: map[int]SliderCalibration{0: {12, 508, 1010}},
			wantSkipped: 6,
		},
		{
			name:    "syntax error",
			input:   "sliders: [unclosed\n  - : :\n",
			wantErr: "parse calibration file",
		},
		{
			name:    "newer file version",
			input:   "version: 99\nsliders:\n  0: {raw_0: 12, raw_50: 508, raw_100: 1010}\n",
			wantErr: "newer than",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cal, skipped, err := parseCalibration([]byte(tt.input))

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tt.wantErr)
				}

				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if !reflect.DeepEqual(cal.Sliders, tt.wantSliders) {
				t.Errorf("sliders = %+v, want %+v", cal.Sliders, tt.wantSliders)
			}

			if len(skipped) != tt.wantSkipped {
				t.Errorf("skipped = %v, want %d entries", skipped, tt.wantSkipped)
			}
		})
	}
}

func TestBackupCalibrationFile(t *testing.T) {
	path := tempCalibrationPath(t)

	if err := backupCalibrationFile(path); err != errNoCalibrationFile {
		t.Errorf("without a file: err = %v", err)
	}

	ioutil.WriteFile(path+".bak", []byte("old backup"), 0644)
	ioutil.WriteFile(path, []byte("current"), 0644)

	if err := backupCalibrationFile(path); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("the calibration file should be gone")
	}

	if data, _ := ioutil.ReadFile(path + ".bak"); string(data) != "current" {
		t.Errorf("backup contains %q", data)
	}
}

func TestWatchCalibrationFile(t *testing.T) {
	path := tempCalibrationPath(t)

	changes := make(chan struct{}, 10)
	stop := make(chan struct{})
	defer close(stop)

	if err := watchCalibrationFile(path, stop, func() { changes <- struct{}{} }); err != nil {
		t.Fatalf("watch: %v", err)
	}

	waitForChange := func(what string) {
		t.Helper()

		select {
		case <-changes:
		case <-time.After(3 * time.Second):
			t.Fatalf("no change reported for: %s", what)
		}
	}

	// unrelated files are ignored
	ioutil.WriteFile(filepath.Join(filepath.Dir(path), "other.txt"), []byte("x"), 0644)

	cal := &Calibration{SliderCount: 1, Sliders: map[int]SliderCalibration{0: {12, 508, 1010}}}
	if err := saveCalibrationFile(path, cal); err != nil {
		t.Fatal(err)
	}

	waitForChange("creating the file")

	select {
	case <-changes:
		t.Error("a single save was reported twice or the unrelated file was reported")
	case <-time.After(300 * time.Millisecond):
	}

	if err := saveCalibrationFile(path, cal); err != nil {
		t.Fatal(err)
	}

	waitForChange("replacing the file")

	os.Remove(path)
	waitForChange("removing the file")
}
