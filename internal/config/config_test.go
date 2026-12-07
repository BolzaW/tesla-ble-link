package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const validTOML = `
[general]
log_level = "debug"
log_format = "json"

[ble]
vin = "lrw3e7fa1mc123456"
adapter = "hci1"
private_key_path = "/etc/tesla-ble-link/private.pem"
command_timeout_sec = 12
idle_disconnect_sec = 20

[polling]
vcsec_interval_sec = 45
infotainment_interval_sec = 90
charging_interval_sec = 15
away_interval_sec = 180
wake_on_command = true

[mqtt]
broker = "tcp://192.168.1.10:1883"
username = "mqtt_user"
password = "mqtt_password"
base_topic = "/tesla-ble-link/"
ha_discovery = true
ha_discovery_prefix = "homeassistant"

[http]
enabled = true
listen = "127.0.0.1:8088"
`

func TestParseValidConfig(t *testing.T) {
	cfg, err := Parse([]byte(validTOML))
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}

	if cfg.General.LogLevel != "debug" || cfg.General.LogFormat != "json" {
		t.Errorf("unexpected general config: %+v", cfg.General)
	}
	if cfg.BLE.VIN != "LRW3E7FA1MC123456" {
		t.Errorf("expected normalized uppercase VIN, got %q", cfg.BLE.VIN)
	}
	if cfg.BLE.Adapter != "hci1" {
		t.Errorf("expected hci1, got %q", cfg.BLE.Adapter)
	}
	if cfg.BLE.CommandTimeout() != 12*time.Second || cfg.BLE.IdleDisconnect() != 20*time.Second {
		t.Errorf("unexpected BLE durations: timeout=%v idle=%v", cfg.BLE.CommandTimeout(), cfg.BLE.IdleDisconnect())
	}
	if cfg.Polling.VCSECInterval() != 45*time.Second || cfg.Polling.ChargingInterval() != 15*time.Second {
		t.Errorf("unexpected polling durations: %+v", cfg.Polling)
	}
	if cfg.MQTT.BaseTopic != "tesla-ble-link" {
		t.Errorf("expected trimmed base_topic, got %q", cfg.MQTT.BaseTopic)
	}
}

func TestParseDefaults(t *testing.T) {
	minimal := `
[ble]
vin = "LRW3E7FA1MC123456"
private_key_path = "/etc/tesla-ble-link/private.pem"

[mqtt]
broker = "tcp://localhost:1883"
`
	cfg, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}

	if cfg.General.LogLevel != "info" || cfg.General.LogFormat != "text" {
		t.Errorf("unexpected default general config: %+v", cfg.General)
	}
	if cfg.BLE.Adapter != "hci0" {
		t.Errorf("expected default adapter hci0, got %q", cfg.BLE.Adapter)
	}
	if cfg.Polling.WakeOnCommand {
		t.Errorf("expected wake_on_command default false")
	}
	if !cfg.MQTT.HADiscovery || cfg.MQTT.HADiscoveryPrefix != "homeassistant" {
		t.Errorf("unexpected default MQTT discovery config: %+v", cfg.MQTT)
	}
	if !cfg.HTTP.Enabled || cfg.HTTP.Listen != "0.0.0.0:8088" {
		t.Errorf("unexpected default HTTP config: %+v", cfg.HTTP)
	}
}

func TestParseRejectsUnknownKeys(t *testing.T) {
	bad := `
[ble]
vin = "LRW3E7FA1MC123456"
private_key_path = "/etc/tesla-ble-link/private.pem"
unknown_option = true

[mqtt]
broker = "tcp://localhost:1883"
`
	_, err := Parse([]byte(bad))
	if err == nil || !strings.Contains(err.Error(), "ble.unknown_option") {
		t.Fatalf("expected unknown key error, got: %v", err)
	}
}

func TestParseValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		toml    string
		wantSub string
	}{
		{
			name: "invalid VIN",
			toml: `
[ble]
vin = "SHORTVIN"
private_key_path = "/tmp/private.pem"
[mqtt]
broker = "tcp://localhost:1883"
`,
			wantSub: "ble.vin",
		},
		{
			name: "invalid adapter",
			toml: `
[ble]
vin = "LRW3E7FA1MC123456"
adapter = "eth0"
private_key_path = "/tmp/private.pem"
[mqtt]
broker = "tcp://localhost:1883"
`,
			wantSub: "ble.adapter",
		},
		{
			name: "missing private key",
			toml: `
[ble]
vin = "LRW3E7FA1MC123456"
[mqtt]
broker = "tcp://localhost:1883"
`,
			wantSub: "ble.private_key_path",
		},
		{
			name: "invalid mqtt broker",
			toml: `
[ble]
vin = "LRW3E7FA1MC123456"
private_key_path = "/tmp/private.pem"
[mqtt]
broker = "not-a-url"
`,
			wantSub: "mqtt.broker",
		},
		{
			name: "too aggressive vcsec interval",
			toml: `
[ble]
vin = "LRW3E7FA1MC123456"
private_key_path = "/tmp/private.pem"
[polling]
vcsec_interval_sec = 2
[mqtt]
broker = "tcp://localhost:1883"
`,
			wantSub: "polling.vcsec_interval_sec",
		},
		{
			name: "invalid log format",
			toml: `
[general]
log_format = "yaml"
[ble]
vin = "LRW3E7FA1MC123456"
private_key_path = "/tmp/private.pem"
[mqtt]
broker = "tcp://localhost:1883"
`,
			wantSub: "general.log_format",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.toml))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("expected error containing %q, got %v", tc.wantSub, err)
			}
		})
	}
}

func TestLoadFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tesla-ble-link.toml")
	if err := os.WriteFile(path, []byte(validTOML), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.BLE.VIN != "LRW3E7FA1MC123456" {
		t.Fatalf("unexpected VIN: %q", cfg.BLE.VIN)
	}
}

func TestParseLogLevel(t *testing.T) {
	lvl, err := ParseLogLevel("WARN")
	if err != nil || lvl != slog.LevelWarn {
		t.Fatalf("expected slog.LevelWarn, got %v (err=%v)", lvl, err)
	}
	if _, err := ParseLogLevel("verbose"); err == nil {
		t.Fatal("expected error for invalid log level")
	}
}
