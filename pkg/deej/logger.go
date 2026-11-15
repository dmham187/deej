package deej

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/omriharel/deej/pkg/deej/util"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const (
	buildTypeNone    = ""
	buildTypeDev     = "dev"
	buildTypeRelease = "release"

	logDirectory = "logs"
	logFilename  = "deej-latest-run.log"
)

// logDirectoryPath returns the logs directory next to the executable. If the executable's
// location can't be determined, it falls back to the (relative) working directory
func logDirectoryPath() string {
	exeDir, err := util.ExecutableDir()
	if err != nil {
		return logDirectory
	}

	return filepath.Join(exeDir, logDirectory)
}

// NewLogger provides a logger instance for the whole program
func NewLogger(buildType string) (*zap.SugaredLogger, error) {
	logger, _, err := newLogger(buildType, logDirectoryPath())

	// a release build has no console: whatever Go itself prints when the program dies (an unrecovered panic
	// in any goroutine, a fatal runtime error) would be lost. Send it to the log file
	if err == nil && buildType == buildTypeRelease && openLogFile != nil {
		redirectCrashOutput(openLogFile)
	}

	return logger, err
}

// the log file newLogger opened last, so that NewLogger can point the crash output at it
var openLogFile *os.File

// newLogger builds the logger, writing to <logDir>/deej-latest-run.log (truncated per run).
// The returned function closes the log file (it is safe to call even if there is no file).
// Failing to set up the file never fails the logger: it falls back to stderr only and logs a warning.
func newLogger(buildType string, logDir string) (*zap.SugaredLogger, func() error, error) {
	isRelease := buildType == buildTypeRelease

	// all build types: make it readable
	timeEncoder := func(t time.Time, enc zapcore.PrimitiveArrayEncoder) {
		enc.AppendString(t.Format("2006-01-02 15:04:05.000"))
	}

	nameEncoder := func(s string, enc zapcore.PrimitiveArrayEncoder) {
		enc.AppendString(fmt.Sprintf("%-27s", s))
	}

	var fileEncoderConfig zapcore.EncoderConfig
	var level zapcore.Level
	var options []zap.Option

	if isRelease {
		// release: info and above, log to file only (no UI)
		fileEncoderConfig = zap.NewProductionEncoderConfig()
		level = zapcore.InfoLevel
		options = []zap.Option{zap.AddCaller(), zap.AddStacktrace(zapcore.ErrorLevel)}
	} else {
		// development: debug and above, colorful on stderr, plain text in the file
		fileEncoderConfig = zap.NewDevelopmentEncoderConfig()
		level = zapcore.DebugLevel
		options = []zap.Option{zap.Development(), zap.AddCaller(), zap.AddStacktrace(zapcore.WarnLevel)}
	}

	fileEncoderConfig.EncodeLevel = zapcore.CapitalLevelEncoder
	fileEncoderConfig.EncodeCaller = nil
	fileEncoderConfig.EncodeTime = timeEncoder
	fileEncoderConfig.EncodeName = nameEncoder

	stderrEncoderConfig := fileEncoderConfig
	if !isRelease {
		// make it colorful
		stderrEncoderConfig.EncodeLevel = zapcore.CapitalColorLevelEncoder
	}

	var cores []zapcore.Core
	closeFile := func() error { return nil }
	logFilePath := filepath.Join(logDir, logFilename)

	var setupErr error
	if setupErr = util.EnsureDirExists(logDir); setupErr == nil {
		var file *os.File

		// os.Create truncates: the file only ever holds the latest run
		if file, setupErr = os.Create(logFilePath); setupErr == nil {
			cores = append(cores, zapcore.NewCore(zapcore.NewConsoleEncoder(fileEncoderConfig), zapcore.AddSync(file), level))
			closeFile = file.Close
			openLogFile = file
		} else {
			setupErr = fmt.Errorf("open log file: %w", setupErr)
		}
	}

	// stderr for dev builds, and as the fallback when there is no file to write to
	if !isRelease || setupErr != nil {
		cores = append(cores, zapcore.NewCore(zapcore.NewConsoleEncoder(stderrEncoderConfig), zapcore.Lock(os.Stderr), level))
	}

	logger := zap.New(zapcore.NewTee(cores...), options...)

	// no reason not to use the sugared logger - it's fast enough for anything we're gonna do
	sugar := logger.Sugar()

	if setupErr != nil {
		sugar.Warnw("Can't write log file, logging to stderr only",
			"logFile", logFilePath,
			"error", setupErr)
	} else {
		sugar.Infof("Logging to file: %s", logFilePath)
	}

	return sugar, closeFile, nil
}
