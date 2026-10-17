package deej

import (
	"path/filepath"

	"github.com/omriharel/deej/pkg/deej/util"
)

const userConfigFilename = "config.yaml"

// userConfigFilepath is where deej reads config.yaml from. It is resolved once when the config is created
var userConfigFilepath = userConfigFilename

// configPathOverride holds the value of the --config flag, if one was given
var configPathOverride string

// SetConfigPath makes deej use the given file as its config.yaml instead of looking for it
// next to the executable. It has to be called before NewDeej
func SetConfigPath(path string) {
	configPathOverride = path
}

// resolveUserConfigPath decides which config.yaml to use. Order of preference:
//  1. the path given with --config
//  2. config.yaml next to the executable (the normal case, also when started by autostart)
//  3. config.yaml in the working directory (what older versions did, and what "go run" needs)
//
// If none of them exists, the one next to the executable is returned, so that error
// messages point to the place where the file belongs
func resolveUserConfigPath() string {
	return resolveConfigPath(configPathOverride, executableDirOrEmpty(), util.FileExists)
}

func resolveConfigPath(override string, exeDir string, exists func(string) bool) string {
	if override != "" {
		return absolutePath(override)
	}

	next := userConfigFilename
	if exeDir != "" {
		next = filepath.Join(exeDir, userConfigFilename)
	}

	if exists(next) {
		return next
	}

	if exists(userConfigFilename) {
		return absolutePath(userConfigFilename)
	}

	return next
}

func executableDirOrEmpty() string {
	dir, err := util.ExecutableDir()
	if err != nil {
		return ""
	}

	return dir
}

func absolutePath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return path
	}

	return absolute
}

// calibrationFilePath puts calibration.yaml next to the config file in use
func calibrationFilePath() string {
	return filepath.Join(filepath.Dir(userConfigFilepath), calibrationFilepath)
}
