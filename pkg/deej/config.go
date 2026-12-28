package deej

import (
	"crypto/sha256"
	"fmt"
	"io/ioutil"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/spf13/viper"
	"go.uber.org/zap"

	"github.com/omriharel/deej/pkg/deej/util"
)

// CanonicalConfig provides application-wide access to configuration fields,
// as well as loading/file watching logic for deej's configuration file
type CanonicalConfig struct {
	SliderMapping *sliderMap

	ConnectionInfo struct {
		COMPort  string
		BaudRate int
	}

	// USB vendor/product IDs ("VID:PID", PID may be "*") that auto-detection considers; empty means built-in defaults
	USBIDs []string

	InvertSliders bool

	NoiseReductionLevel string

	// how long to wait at most between reconnection attempts to the controller
	ReconnectMaxInterval time.Duration

	// how long the controller may stay silent before the connection is considered dead (0 disables)
	ConnectionTimeout time.Duration

	// GPIO numbers of the sliders, slider 0 first (controller.pins, ADR-0012). nil means the section is absent
	// (or invalid) and the firmware uses its built-in defaults
	ControllerPins []int

	// how slider positions become volumes (ADR-0014): the curve for all sliders, how many dB the "log" curve
	// spans, and curves for single sliders
	VolumeCurve        string
	VolumeCurveRangeDB float64
	SliderCurves       map[int]string

	// true if controller.pins is set but not a usable list. The client then leaves the controller's pins alone,
	// instead of treating a typo like an absent section and sending the firmware defaults
	ControllerPinsInvalid bool

	logger            *zap.SugaredLogger
	notifier           Notifier
	stopWatcherChannel chan bool

	reloadConsumers []chan bool

	// the settings page announces what it is about to write, so the reload it causes stays quiet (ADR-0009)
	selfWriteLock  sync.Mutex
	selfWriteSum   [sha256.Size]byte
	selfWriteUntil time.Time

	userConfig     *viper.Viper
	internalConfig *viper.Viper
}

const (
	internalConfigFilepath = "preferences.yaml"

	internalConfigName = "preferences"

	configType = "yaml"

	configKeySliderMapping       = "slider_mapping"
	configKeyInvertSliders       = "invert_sliders"
	configKeyCOMPort             = "com_port"
	configKeyBaudRate            = "baud_rate"
	configKeyUSBIDs              = "usb_ids"
	configKeyNoiseReductionLevel = "noise_reduction"
	configKeyReconnectMaxSeconds = "reconnect_max_interval_seconds"
	configKeyConnectionTimeout   = "connection_timeout_seconds"
	configKeyControllerPins      = "controller.pins"
	configKeyVolumeCurve         = "volume_curve"
	configKeyVolumeCurveRange    = "volume_curve_range_db"
	configKeySliderCurves        = "slider_curves"

	defaultCOMPort  = autoPortName
	defaultBaudRate = 9600

	defaultReconnectMaxSeconds = 10
	defaultConnectionTimeout   = 5
)

// resolved at runtime: the logs directory next to the executable
var internalConfigPath = logDirectoryPath()

var defaultSliderMapping = func() *sliderMap {
	emptyMap := newSliderMap()
	emptyMap.set(0, []string{masterSessionName})

	return emptyMap
}()

// NewConfig creates a config instance for the deej object and sets up viper instances for deej's config files
func NewConfig(logger *zap.SugaredLogger, notifier Notifier) (*CanonicalConfig, error) {
	logger = logger.Named("config")

	cc := &CanonicalConfig{
		logger:             logger,
		notifier:           notifier,
		reloadConsumers:    []chan bool{},
		stopWatcherChannel: make(chan bool),
	}

	// distinguish between the user-provided config (config.yaml) and the internal config (logs/preferences.yaml)
	userConfig := viper.New()
	userConfigFilepath = resolveUserConfigPath()
	userConfig.SetConfigFile(userConfigFilepath)
	userConfig.SetConfigType(configType)

	userConfig.SetDefault(configKeySliderMapping, map[string][]string{})
	userConfig.SetDefault(configKeyInvertSliders, false)
	userConfig.SetDefault(configKeyCOMPort, defaultCOMPort)
	userConfig.SetDefault(configKeyBaudRate, defaultBaudRate)
	userConfig.SetDefault(configKeyReconnectMaxSeconds, defaultReconnectMaxSeconds)
	userConfig.SetDefault(configKeyConnectionTimeout, defaultConnectionTimeout)

	internalConfig := viper.New()
	internalConfig.SetConfigName(internalConfigName)
	internalConfig.SetConfigType(configType)
	internalConfig.AddConfigPath(internalConfigPath)

	cc.userConfig = userConfig
	cc.internalConfig = internalConfig

	logger.Debug("Created config instance")

	return cc, nil
}

// Load reads deej's config files from disk and tries to parse them
func (cc *CanonicalConfig) Load() error {
	cc.logger.Debugw("Loading config", "path", userConfigFilepath)

	// make sure it exists
	if !util.FileExists(userConfigFilepath) {
		cc.logger.Warnw("Config file not found", "path", userConfigFilepath)
		cc.notifier.Notify("Can't find configuration!",
			fmt.Sprintf("Expected it at %s. Copy config.yaml.example there as config.yaml and re-launch", userConfigFilepath))

		return fmt.Errorf("config file doesn't exist: %s", userConfigFilepath)
	}

	// load the user config
	if err := cc.userConfig.ReadInConfig(); err != nil {
		cc.logger.Warnw("Viper failed to read user config", "error", err)

		// if the error is yaml-format-related, show a sensible error. otherwise, show 'em to the logs
		if strings.Contains(err.Error(), "yaml:") {
			cc.notifier.Notify("Invalid configuration!",
				fmt.Sprintf("Please make sure %s is in a valid YAML format.", userConfigFilepath))
		} else {
			cc.notifier.Notify("Error loading configuration!", "Please check deej's logs for more details.")
		}

		return fmt.Errorf("read user config: %w", err)
	}

	// load the internal config - this doesn't have to exist, so it can error
	if err := cc.internalConfig.ReadInConfig(); err != nil {
		cc.logger.Debugw("Viper failed to read internal config", "error", err, "reminder", "this is fine")
	}

	// canonize the configuration with viper's helpers
	if err := cc.populateFromVipers(); err != nil {
		cc.logger.Warnw("Failed to populate config fields", "error", err)
		return fmt.Errorf("populate config fields: %w", err)
	}

	cc.logger.Info("Loaded config successfully")
	cc.logger.Infow("Config values",
		"sliderMapping", cc.SliderMapping,
		"connectionInfo", cc.ConnectionInfo,
		"invertSliders", cc.InvertSliders,
		"controllerPins", cc.ControllerPins)

	return nil
}

// SubscribeToChanges allows external components to receive updates when the config is reloaded
func (cc *CanonicalConfig) SubscribeToChanges() chan bool {
	c := make(chan bool)
	cc.reloadConsumers = append(cc.reloadConsumers, c)

	return c
}

// configFileDebounce is how long the watcher waits after the last event before reloading. Editors and atomic
// replacements emit several events for a single save
const configFileDebounce = 100 * time.Millisecond

// WatchConfigFileChanges starts watching for configuration file changes
// and attempts reloading the config when they happen.
//
// This is our own fsnotify watcher instead of viper's WatchConfig: viper's gives up for good as soon as it sees
// the file being removed, which is exactly what replacing the file atomically (the settings page, many editors)
// looks like on Windows. Besides writes, file creation counts as a change for the same reason
func (cc *CanonicalConfig) WatchConfigFileChanges() {
	cc.logger.Debugw("Starting to watch user config file for changes", "path", userConfigFilepath)

	configPath := filepath.Clean(userConfigFilepath)

	watcher, err := fsnotify.NewWatcher()
	if err == nil {
		defer watcher.Close()

		// the whole directory: the file itself disappears and reappears when it is replaced
		err = watcher.Add(filepath.Dir(configPath))
	}

	if err != nil {
		cc.logger.Warnw("Can't watch the config file for changes, edits need a restart", "error", err)
		<-cc.stopWatcherChannel

		return
	}

	events := watcher.Events
	lastSum, _ := fileSum(configPath)

	var timer *time.Timer
	var timerChannel <-chan time.Time

	for {
		select {
		case <-cc.stopWatcherChannel:
			cc.logger.Debug("Stopping user config file watcher")

			if timer != nil {
				timer.Stop()
			}

			return

		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}

			// Write: edited in place. Create: replaced by renaming another file over it. Remove and Rename are
			// the file being briefly gone, nothing to load yet
			if event.Op&(fsnotify.Write|fsnotify.Create) == 0 || !sameConfigFile(event.Name, configPath) {
				continue
			}

			if timer == nil {
				timer = time.NewTimer(configFileDebounce)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}

				timer.Reset(configFileDebounce)
			}

			timerChannel = timer.C

		case watchErr, ok := <-watcher.Errors:
			if ok {
				cc.logger.Warnw("Config file watcher error", "error", watchErr)
			}

		case <-timerChannel:
			timerChannel = nil

			// many events, same content: nothing to do
			sum, readErr := fileSum(configPath)
			if readErr != nil || sum == lastSum {
				continue
			}

			lastSum = sum

			cc.logger.Debug("Config file modified, attempting reload")

			if err := cc.Load(); err != nil {
				cc.logger.Warnw("Failed to reload config file", "error", err)
				continue
			}

			cc.logger.Info("Reloaded config successfully")

			// changes made through the settings page are visible there, no need for a toast
			if cc.isSelfWrite() {
				cc.logger.Debug("Config was written by the settings page, skipping the notification")
			} else {
				cc.notifier.Notify("Configuration reloaded!", "Your changes have been applied.")
			}

			cc.onConfigReloaded()
		}
	}
}

func fileSum(path string) ([sha256.Size]byte, error) {
	data, err := ioutil.ReadFile(path)
	if err != nil {
		return [sha256.Size]byte{}, err
	}

	return sha256.Sum256(data), nil
}

// sameConfigFile compares the path of an event with the config path. Windows paths ignore case
func sameConfigFile(eventPath string, configPath string) bool {
	eventPath = filepath.Clean(eventPath)

	if runtime.GOOS == "windows" {
		return strings.EqualFold(eventPath, configPath)
	}

	return eventPath == configPath
}

// selfWriteWindow is how long an announced write is recognised
const selfWriteWindow = 10 * time.Second

// NoteSelfWrite announces that the settings page is about to replace config.yaml with content whose SHA-256 is
// sum. The reload that follows is applied as usual but doesn't show the "Configuration reloaded" notification.
// Matching by content means a manual edit made at the same moment still notifies
func (cc *CanonicalConfig) NoteSelfWrite(sum [sha256.Size]byte) {
	cc.selfWriteLock.Lock()
	defer cc.selfWriteLock.Unlock()

	cc.selfWriteSum = sum
	cc.selfWriteUntil = time.Now().Add(selfWriteWindow)
}

// isSelfWrite tells whether the config file currently holds what the settings page announced
func (cc *CanonicalConfig) isSelfWrite() bool {
	cc.selfWriteLock.Lock()
	sum, until := cc.selfWriteSum, cc.selfWriteUntil
	cc.selfWriteLock.Unlock()

	if time.Now().After(until) {
		return false
	}

	data, err := ioutil.ReadFile(userConfigFilepath)
	if err != nil {
		return false
	}

	return sha256.Sum256(data) == sum
}

// StopWatchingConfigFile signals our filesystem watcher to stop
func (cc *CanonicalConfig) StopWatchingConfigFile() {
	cc.stopWatcherChannel <- true
}

func (cc *CanonicalConfig) populateFromVipers() error {

	// merge the slider mappings from the user and internal configs
	cc.SliderMapping = sliderMapFromConfigs(
		cc.userConfig.GetStringMapStringSlice(configKeySliderMapping),
		cc.internalConfig.GetStringMapStringSlice(configKeySliderMapping),
	)

	// get the rest of the config fields - viper saves us a lot of effort here
	cc.ConnectionInfo.COMPort = cc.userConfig.GetString(configKeyCOMPort)
	cc.USBIDs = cc.userConfig.GetStringSlice(configKeyUSBIDs)

	cc.ConnectionInfo.BaudRate = cc.userConfig.GetInt(configKeyBaudRate)
	if cc.ConnectionInfo.BaudRate <= 0 {
		cc.logger.Warnw("Invalid baud rate specified, using default value",
			"key", configKeyBaudRate,
			"invalidValue", cc.ConnectionInfo.BaudRate,
			"defaultValue", defaultBaudRate)

		cc.ConnectionInfo.BaudRate = defaultBaudRate
	}

	cc.InvertSliders = cc.userConfig.GetBool(configKeyInvertSliders)
	cc.NoiseReductionLevel = cc.userConfig.GetString(configKeyNoiseReductionLevel)

	reconnectMaxSeconds := cc.userConfig.GetInt(configKeyReconnectMaxSeconds)
	if reconnectMaxSeconds < 1 {
		cc.logger.Warnw("Invalid reconnect interval specified, using default value",
			"key", configKeyReconnectMaxSeconds,
			"invalidValue", reconnectMaxSeconds,
			"defaultValue", defaultReconnectMaxSeconds)

		reconnectMaxSeconds = defaultReconnectMaxSeconds
	}

	cc.ReconnectMaxInterval = time.Duration(reconnectMaxSeconds) * time.Second

	connectionTimeoutSeconds := cc.userConfig.GetInt(configKeyConnectionTimeout)
	if connectionTimeoutSeconds < 0 {
		cc.logger.Warnw("Invalid connection timeout specified, using default value",
			"key", configKeyConnectionTimeout,
			"invalidValue", connectionTimeoutSeconds,
			"defaultValue", defaultConnectionTimeout)

		connectionTimeoutSeconds = defaultConnectionTimeout
	}

	cc.ConnectionTimeout = time.Duration(connectionTimeoutSeconds) * time.Second

	cc.loadVolumeCurves()

	cc.ControllerPins = cc.controllerPinsFromConfig()
	cc.ControllerPinsInvalid = cc.ControllerPins == nil && cc.userConfig.IsSet(configKeyControllerPins)

	cc.logger.Debug("Populated config fields from vipers")

	return nil
}

func (cc *CanonicalConfig) onConfigReloaded() {
	cc.logger.Debug("Notifying consumers about configuration reload")

	for _, consumer := range cc.reloadConsumers {
		consumer <- true
	}
}

// controllerPinsFromConfig reads controller.pins. It returns nil for an absent section and for an invalid list;
// ControllerPinsInvalid tells the two apart
func (cc *CanonicalConfig) controllerPinsFromConfig() []int {
	if !cc.userConfig.IsSet(configKeyControllerPins) {
		return nil
	}

	pins, err := parseControllerPins(cc.userConfig.Get(configKeyControllerPins))
	if err != nil {
		cc.logger.Warnw("Invalid controller pins specified, the controller's pins are left alone",
			"key", configKeyControllerPins,
			"error", err)

		return nil
	}

	return pins
}
