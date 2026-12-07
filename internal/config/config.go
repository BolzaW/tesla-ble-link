package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

var vinRegexp = regexp.MustCompile(`^[A-HJ-NPR-Z0-9]{17}$`)

// Config holds the full tesla-ble-link configuration loaded from TOML.
type Config struct {
	General GeneralConfig `toml:"general"`
	BLE     BLEConfig     `toml:"ble"`
	Polling PollingConfig `toml:"polling"`
	MQTT    MQTTConfig    `toml:"mqtt"`
	HTTP    HTTPConfig    `toml:"http"`
}

// GeneralConfig controls process-wide logging settings.
type GeneralConfig struct {
	LogLevel  string `toml:"log_level"`
	LogFormat string `toml:"log_format"`
}

// BLEConfig controls Tesla BLE transport and adapter parameters.
type BLEConfig struct {
	VIN               string `toml:"vin"`
	Adapter           string `toml:"adapter"`
	PrivateKeyPath    string `toml:"private_key_path"`
	CommandTimeoutSec int    `toml:"command_timeout_sec"`
	IdleDisconnectSec int    `toml:"idle_disconnect_sec"`
}

// PollingConfig controls VCSEC vs Infotainment polling cadence and wake safety.
type PollingConfig struct {
	VCSECIntervalSec        int  `toml:"vcsec_interval_sec"`
	InfotainmentIntervalSec int  `toml:"infotainment_interval_sec"`
	ChargingIntervalSec     int  `toml:"charging_interval_sec"`
	AwayIntervalSec         int  `toml:"away_interval_sec"`
	WakeOnCommand           bool `toml:"wake_on_command"`
}

// MQTTConfig controls MQTT broker connection and Home Assistant discovery.
type MQTTConfig struct {
	Broker            string `toml:"broker"`
	Username          string `toml:"username"`
	Password          string `toml:"password"`
	BaseTopic         string `toml:"base_topic"`
	HADiscovery       bool   `toml:"ha_discovery"`
	HADiscoveryPrefix string `toml:"ha_discovery_prefix"`
	AllowUnlock       bool   `toml:"allow_unlock"`
}

// HTTPConfig controls the optional lightweight HTTP health/status server.
type HTTPConfig struct {
	Enabled bool   `toml:"enabled"`
	Listen  string `toml:"listen"`
}

// Default returns a Config populated with safe defaults.
func Default() Config {
	return Config{
		General: GeneralConfig{
			LogLevel:  "info",
			LogFormat: "text",
		},
		BLE: BLEConfig{
			Adapter:           "hci0",
			CommandTimeoutSec: 10,
			IdleDisconnectSec: 15,
		},
		Polling: PollingConfig{
			VCSECIntervalSec:        60,
			InfotainmentIntervalSec: 60,
			ChargingIntervalSec:     20,
			AwayIntervalSec:         120,
			WakeOnCommand:           false,
		},
		MQTT: MQTTConfig{
			BaseTopic:         "tesla-ble-link",
			HADiscovery:       true,
			HADiscoveryPrefix: "homeassistant",
		},
		HTTP: HTTPConfig{
			Enabled: true,
			Listen:  "0.0.0.0:8088",
		},
	}
}

// Load reads, parses, and validates a TOML configuration file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	return Parse(data)
}

// Parse decodes and validates TOML configuration bytes.
func Parse(data []byte) (*Config, error) {
	cfg := Default()
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil, fmt.Errorf("decode toml: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown config key(s): %s", strings.Join(keys, ", "))
	}

	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) normalize() {
	c.General.LogLevel = strings.ToLower(strings.TrimSpace(c.General.LogLevel))
	c.General.LogFormat = strings.ToLower(strings.TrimSpace(c.General.LogFormat))
	c.BLE.VIN = strings.ToUpper(strings.TrimSpace(c.BLE.VIN))
	c.BLE.Adapter = strings.TrimSpace(c.BLE.Adapter)
	c.BLE.PrivateKeyPath = strings.TrimSpace(c.BLE.PrivateKeyPath)
	c.MQTT.Broker = strings.TrimSpace(c.MQTT.Broker)
	c.MQTT.BaseTopic = strings.Trim(strings.TrimSpace(c.MQTT.BaseTopic), "/")
	c.MQTT.HADiscoveryPrefix = strings.Trim(strings.TrimSpace(c.MQTT.HADiscoveryPrefix), "/")
	c.HTTP.Listen = strings.TrimSpace(c.HTTP.Listen)
}

// Validate checks all configuration fields for validity.
func (c *Config) Validate() error {
	var errs []error

	if _, err := ParseLogLevel(c.General.LogLevel); err != nil {
		errs = append(errs, fmt.Errorf("general.log_level: %w", err))
	}
	if c.General.LogFormat != "text" && c.General.LogFormat != "json" {
		errs = append(errs, fmt.Errorf("general.log_format: must be 'text' or 'json', got %q", c.General.LogFormat))
	}

	if err := ValidateVIN(c.BLE.VIN); err != nil {
		errs = append(errs, fmt.Errorf("ble.vin: %w", err))
	}
	if err := ValidateAdapter(c.BLE.Adapter); err != nil {
		errs = append(errs, fmt.Errorf("ble.adapter: %w", err))
	}
	if c.BLE.PrivateKeyPath == "" {
		errs = append(errs, errors.New("ble.private_key_path: must not be empty"))
	}
	if c.BLE.CommandTimeoutSec <= 0 {
		errs = append(errs, fmt.Errorf("ble.command_timeout_sec: must be > 0, got %d", c.BLE.CommandTimeoutSec))
	}
	if c.BLE.IdleDisconnectSec < 0 {
		errs = append(errs, fmt.Errorf("ble.idle_disconnect_sec: must be >= 0, got %d", c.BLE.IdleDisconnectSec))
	}

	if c.Polling.VCSECIntervalSec < 5 {
		errs = append(errs, fmt.Errorf("polling.vcsec_interval_sec: must be >= 5, got %d", c.Polling.VCSECIntervalSec))
	}
	if c.Polling.InfotainmentIntervalSec < 10 {
		errs = append(errs, fmt.Errorf("polling.infotainment_interval_sec: must be >= 10, got %d", c.Polling.InfotainmentIntervalSec))
	}
	if c.Polling.ChargingIntervalSec < 5 {
		errs = append(errs, fmt.Errorf("polling.charging_interval_sec: must be >= 5, got %d", c.Polling.ChargingIntervalSec))
	}
	if c.Polling.AwayIntervalSec < 10 {
		errs = append(errs, fmt.Errorf("polling.away_interval_sec: must be >= 10, got %d", c.Polling.AwayIntervalSec))
	}

	if c.MQTT.Broker == "" {
		errs = append(errs, errors.New("mqtt.broker: must not be empty"))
	} else {
		u, err := url.Parse(c.MQTT.Broker)
		if err != nil || u.Scheme == "" || u.Host == "" {
			errs = append(errs, fmt.Errorf("mqtt.broker: invalid URL %q (expected e.g. tcp://host:1883)", c.MQTT.Broker))
		}
	}
	if c.MQTT.BaseTopic == "" {
		errs = append(errs, errors.New("mqtt.base_topic: must not be empty"))
	}
	if c.MQTT.HADiscovery && c.MQTT.HADiscoveryPrefix == "" {
		errs = append(errs, errors.New("mqtt.ha_discovery_prefix: must not be empty when ha_discovery is true"))
	}

	if c.HTTP.Enabled && c.HTTP.Listen == "" {
		errs = append(errs, errors.New("http.listen: must not be empty when http.enabled is true"))
	}

	return errors.Join(errs...)
}

// ValidateVIN validates a standard 17-character vehicle identification number.
func ValidateVIN(vin string) error {
	v := strings.ToUpper(strings.TrimSpace(vin))
	if !vinRegexp.MatchString(v) {
		return fmt.Errorf("invalid VIN %q (expected 17 alphanumeric characters, excluding I, O, Q)", vin)
	}
	return nil
}

// ValidateAdapter validates a Linux HCI adapter identifier (empty for default, or hci0..hci15).
func ValidateAdapter(adapter string) error {
	if adapter == "" {
		return nil
	}
	if !strings.HasPrefix(adapter, "hci") {
		return fmt.Errorf("invalid adapter %q (expected hci0..hci15)", adapter)
	}
	id, err := strconv.Atoi(strings.TrimPrefix(adapter, "hci"))
	if err != nil || id < 0 || id > 15 {
		return fmt.Errorf("invalid adapter %q (expected hci0..hci15)", adapter)
	}
	return nil
}

// ParseLogLevel converts a config string into a slog.Level.
func ParseLogLevel(level string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("unsupported log level %q (expected debug, info, warn, or error)", level)
	}
}

func (b BLEConfig) CommandTimeout() time.Duration {
	return time.Duration(b.CommandTimeoutSec) * time.Second
}

func (b BLEConfig) IdleDisconnect() time.Duration {
	return time.Duration(b.IdleDisconnectSec) * time.Second
}

func (p PollingConfig) VCSECInterval() time.Duration {
	return time.Duration(p.VCSECIntervalSec) * time.Second
}

func (p PollingConfig) InfotainmentInterval() time.Duration {
	return time.Duration(p.InfotainmentIntervalSec) * time.Second
}

func (p PollingConfig) ChargingInterval() time.Duration {
	return time.Duration(p.ChargingIntervalSec) * time.Second
}

func (p PollingConfig) AwayInterval() time.Duration {
	return time.Duration(p.AwayIntervalSec) * time.Second
}
