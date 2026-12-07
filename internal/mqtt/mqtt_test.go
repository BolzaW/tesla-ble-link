package mqtt

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/ble"
	"github.com/BolzaW/tesla-ble-link/internal/vehicle"
)

type publishedMsg struct {
	topic    string
	qos      byte
	retained bool
	payload  []byte
}

type mockPublisher struct {
	msgs []publishedMsg
}

func (m *mockPublisher) Publish(topic string, qos byte, retained bool, payload []byte) error {
	cp := make([]byte, len(payload))
	copy(cp, payload)
	m.msgs = append(m.msgs, publishedMsg{
		topic:    topic,
		qos:      qos,
		retained: retained,
		payload:  cp,
	})
	return nil
}

func TestTopicsFormatting(t *testing.T) {
	topics := NewTopics("/tesla-ble-link/", "lrw3e7fa1mc123456", "/homeassistant/")

	if got := topics.Availability(); got != "tesla-ble-link/LRW3E7FA1MC123456/availability" {
		t.Errorf("unexpected availability topic: %s", got)
	}
	if got := topics.StateVCSEC(); got != "tesla-ble-link/LRW3E7FA1MC123456/state/vcsec" {
		t.Errorf("unexpected vcsec topic: %s", got)
	}
	if got := topics.StateCharge(); got != "tesla-ble-link/LRW3E7FA1MC123456/state/charge" {
		t.Errorf("unexpected charge topic: %s", got)
	}
	if got := topics.CommandWildcard(); got != "tesla-ble-link/LRW3E7FA1MC123456/command/+" {
		t.Errorf("unexpected command wildcard: %s", got)
	}
	if got := topics.DiscoveryConfig("sensor", "soc"); got != "homeassistant/sensor/tesla_ble_link_lrw3e7fa1mc123456/soc/config" {
		t.Errorf("unexpected discovery topic: %s", got)
	}
}

func TestBuildDiscoveryMessages(t *testing.T) {
	topics := NewTopics("tesla-ble-link", "LRW3E7FA1MC123456", "homeassistant")
	msgs, err := BuildDiscoveryMessages(topics, "0.6.0")
	if err != nil {
		t.Fatalf("BuildDiscoveryMessages() error: %v", err)
	}
	if len(msgs) < 18 {
		t.Fatalf("expected at least 18 HA discovery entities, got %d", len(msgs))
	}

	seenTopics := map[string]bool{}
	for _, m := range msgs {
		if seenTopics[m.Topic] {
			t.Errorf("duplicate discovery topic: %s", m.Topic)
		}
		seenTopics[m.Topic] = true

		var parsed map[string]any
		if err := json.Unmarshal(m.Payload, &parsed); err != nil {
			t.Errorf("invalid JSON for %s: %v", m.Topic, err)
			continue
		}
		if parsed["availability_topic"] != topics.Availability() {
			t.Errorf("missing/wrong availability_topic on %s: %v", m.Topic, parsed["availability_topic"])
		}
		if parsed["unique_id"] == "" {
			t.Errorf("missing unique_id on %s", m.Topic)
		}
		if _, ok := parsed["device"]; !ok {
			t.Errorf("missing device block on %s", m.Topic)
		}
	}

	required := []string{
		topics.DiscoveryConfig("binary_sensor", "presence"),
		topics.DiscoveryConfig("binary_sensor", "asleep"),
		topics.DiscoveryConfig("binary_sensor", "locked"),
		topics.DiscoveryConfig("binary_sensor", "charge_port_door"),
		topics.DiscoveryConfig("sensor", "soc"),
		topics.DiscoveryConfig("sensor", "charging_state"),
		topics.DiscoveryConfig("sensor", "charge_current"),
		topics.DiscoveryConfig("sensor", "charge_limit"),
		topics.DiscoveryConfig("sensor", "charger_power"),
		topics.DiscoveryConfig("sensor", "rssi"),
		topics.DiscoveryConfig("switch", "charge"),
		topics.DiscoveryConfig("switch", "climate"),
		topics.DiscoveryConfig("lock", "doors"),
		topics.DiscoveryConfig("number", "charge_amps"),
		topics.DiscoveryConfig("number", "charge_limit_control"),
		topics.DiscoveryConfig("button", "wake"),
		topics.DiscoveryConfig("button", "open_charge_port"),
		topics.DiscoveryConfig("button", "force_poll"),
	}
	for _, req := range required {
		if !seenTopics[req] {
			t.Errorf("missing required discovery topic: %s", req)
		}
	}
}

func TestParseCommand(t *testing.T) {
	tests := []struct {
		name        string
		action      string
		payload     string
		allowUnlock bool
		wantAction  ble.Action
		wantValue   int32
		wantForce   bool
		wantErr     error
	}{
		{name: "wake", action: "wake", payload: "PRESS", wantAction: ble.ActionWake},
		{name: "force_poll", action: "force_poll", payload: "PRESS", wantForce: true},
		{name: "lock", action: "lock", payload: "", wantAction: ble.ActionLock},
		{name: "lock_control LOCK", action: "lock_control", payload: "LOCK", wantAction: ble.ActionLock},
		{name: "unlock blocked by default", action: "unlock", payload: "", allowUnlock: false, wantErr: ErrUnlockDisabled},
		{name: "lock_control UNLOCK blocked", action: "lock_control", payload: "UNLOCK", allowUnlock: false, wantErr: ErrUnlockDisabled},
		{name: "lock_control UNLOCK allowed", action: "lock_control", payload: "UNLOCK", allowUnlock: true, wantAction: ble.ActionUnlock},
		{name: "charge ON", action: "charge", payload: "ON", wantAction: ble.ActionChargeStart},
		{name: "charge OFF", action: "charge", payload: "OFF", wantAction: ble.ActionChargeStop},
		{name: "climate ON", action: "climate", payload: "ON", wantAction: ble.ActionClimateOn},
		{name: "climate OFF", action: "climate", payload: "OFF", wantAction: ble.ActionClimateOff},
		{name: "charge_port_open", action: "charge_port_open", payload: "PRESS", wantAction: ble.ActionChargePortOpen},
		{name: "set_amps int", action: "set_amps", payload: "16", wantAction: ble.ActionSetAmps, wantValue: 16},
		{name: "set_amps float from HA", action: "set_amps", payload: "10.0", wantAction: ble.ActionSetAmps, wantValue: 10},
		{name: "set_limit valid", action: "set_limit", payload: "80", wantAction: ble.ActionSetLimit, wantValue: 80},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseCommand(tc.action, tc.payload, tc.allowUnlock)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected error %v, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.ForcePoll != tc.wantForce {
				t.Errorf("ForcePoll=%v, want %v", got.ForcePoll, tc.wantForce)
			}
			if !tc.wantForce && (got.Command.Action != tc.wantAction || got.Command.Value != tc.wantValue) {
				t.Errorf("got cmd %+v, want action=%s value=%d", got.Command, tc.wantAction, tc.wantValue)
			}
		})
	}

	// Out-of-bounds checks
	if _, err := ParseCommand("set_amps", "3", false); err == nil {
		t.Error("expected error for set_amps below 5")
	}
	if _, err := ParseCommand("set_amps", "40", false); err == nil {
		t.Error("expected error for set_amps above 32")
	}
	if _, err := ParseCommand("set_limit", "40", false); err == nil {
		t.Error("expected error for set_limit below 50")
	}
	if _, err := ParseCommand("set_limit", "105", false); err == nil {
		t.Error("expected error for set_limit above 100")
	}
	if _, err := ParseCommand("unknown_action", "", false); err == nil {
		t.Error("expected error for unknown action")
	}
}

func TestPublishSnapshotTo(t *testing.T) {
	pub := &mockPublisher{}
	topics := NewTopics("tesla-ble-link", "LRW3E7FA1MC123456", "homeassistant")
	now := time.Date(2026, 12, 7, 20, 30, 0, 0, time.UTC)

	snap := vehicle.Snapshot{
		State:          vehicle.StateCharging,
		Presence:       true,
		Asleep:         false,
		Locked:         true,
		ChargePortOpen: true,
		RSSI:           -48,
		VCSECUpdatedAt: now,
		Charge: &ble.ChargeState{
			SoC:                  72,
			ChargingState:        "Charging",
			IsCharging:           true,
			ChargeAmps:           16,
			ChargeCurrentRequest: 16,
			ChargeLimitSoC:       80,
			ChargerVoltage:       230,
			ChargerPowerKW:       3.68,
			ChargePortOpen:       true,
			MinutesToLimit:       45,
			UpdatedAt:            now,
		},
		UpdatedAt: now,
	}

	if err := PublishSnapshotTo(pub, topics, snap); err != nil {
		t.Fatalf("PublishSnapshotTo() error: %v", err)
	}
	if len(pub.msgs) != 2 {
		t.Fatalf("expected 2 published messages (vcsec + charge), got %d", len(pub.msgs))
	}
	if pub.msgs[0].topic != topics.StateVCSEC() || !pub.msgs[0].retained {
		t.Errorf("unexpected vcsec msg metadata: %+v", pub.msgs[0])
	}
	if !strings.Contains(string(pub.msgs[0].payload), `"state":"charging"`) {
		t.Errorf("unexpected vcsec payload: %s", string(pub.msgs[0].payload))
	}
	if pub.msgs[1].topic != topics.StateCharge() || !pub.msgs[1].retained {
		t.Errorf("unexpected charge msg metadata: %+v", pub.msgs[1])
	}
	if !strings.Contains(string(pub.msgs[1].payload), `"soc":72`) {
		t.Errorf("unexpected charge payload: %s", string(pub.msgs[1].payload))
	}
}
