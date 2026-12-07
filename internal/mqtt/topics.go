package mqtt

import (
	"fmt"
	"strings"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/ble"
	"github.com/BolzaW/tesla-ble-link/internal/vehicle"
)

// Topics centralizes all MQTT topic paths for a single vehicle.
type Topics struct {
	BaseTopic         string
	VIN               string
	HADiscoveryPrefix string
}

// NewTopics builds a normalized Topics helper.
func NewTopics(baseTopic, vin, haPrefix string) Topics {
	return Topics{
		BaseTopic:         strings.Trim(strings.TrimSpace(baseTopic), "/"),
		VIN:               strings.ToUpper(strings.TrimSpace(vin)),
		HADiscoveryPrefix: strings.Trim(strings.TrimSpace(haPrefix), "/"),
	}
}

func (t Topics) Availability() string {
	return fmt.Sprintf("%s/%s/availability", t.BaseTopic, t.VIN)
}

func (t Topics) StateVCSEC() string {
	return fmt.Sprintf("%s/%s/state/vcsec", t.BaseTopic, t.VIN)
}

func (t Topics) StateCharge() string {
	return fmt.Sprintf("%s/%s/state/charge", t.BaseTopic, t.VIN)
}

func (t Topics) Command(action string) string {
	return fmt.Sprintf("%s/%s/command/%s", t.BaseTopic, t.VIN, action)
}

func (t Topics) CommandWildcard() string {
	return fmt.Sprintf("%s/%s/command/+", t.BaseTopic, t.VIN)
}

func (t Topics) DiscoveryConfig(component, objectID string) string {
	nodeID := "tesla_ble_link_" + strings.ToLower(t.VIN)
	return fmt.Sprintf("%s/%s/%s/%s/config", t.HADiscoveryPrefix, component, nodeID, objectID)
}

// VCSECPayload is the JSON message published to <base>/<vin>/state/vcsec.
type VCSECPayload struct {
	State          vehicle.State `json:"state"`
	Presence       bool          `json:"presence"`
	Asleep         bool          `json:"asleep"`
	Locked         bool          `json:"locked"`
	ChargePortOpen bool          `json:"charge_port_open"`
	RSSI           int16         `json:"rssi"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

// ChargePayload is the JSON message published to <base>/<vin>/state/charge
// (compatible with both Home Assistant sensors and EVCC custom MQTT vehicles).
type ChargePayload struct {
	SoC                  int32     `json:"soc"`
	ChargingState        string    `json:"charging_state"`
	IsCharging           bool      `json:"is_charging"`
	ChargeAmps           int32     `json:"charge_amps"`
	ChargeCurrentRequest int32     `json:"charge_current_request"`
	ChargeLimitSoC       int32     `json:"charge_limit_soc"`
	ChargerVoltage       int32     `json:"charger_voltage"`
	ChargerPowerKW       float64   `json:"charger_power_kw"`
	ChargePortOpen       bool      `json:"charge_port_open"`
	MinutesToLimit       int32     `json:"minutes_to_limit"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// BuildVCSECPayload converts a vehicle.Snapshot into a VCSECPayload.
func BuildVCSECPayload(s vehicle.Snapshot) VCSECPayload {
	ts := s.VCSECUpdatedAt
	if ts.IsZero() {
		ts = s.UpdatedAt
	}
	return VCSECPayload{
		State:          s.State,
		Presence:       s.Presence,
		Asleep:         s.Asleep,
		Locked:         s.Locked,
		ChargePortOpen: s.ChargePortOpen,
		RSSI:           s.RSSI,
		UpdatedAt:      ts,
	}
}

// BuildChargePayload converts a ble.ChargeState into a ChargePayload.
func BuildChargePayload(ch *ble.ChargeState) *ChargePayload {
	if ch == nil {
		return nil
	}
	return &ChargePayload{
		SoC:                  ch.SoC,
		ChargingState:        ch.ChargingState,
		IsCharging:           ch.IsCharging,
		ChargeAmps:           ch.ChargeAmps,
		ChargeCurrentRequest: ch.ChargeCurrentRequest,
		ChargeLimitSoC:       ch.ChargeLimitSoC,
		ChargerVoltage:       ch.ChargerVoltage,
		ChargerPowerKW:       ch.ChargerPowerKW,
		ChargePortOpen:       ch.ChargePortOpen,
		MinutesToLimit:       ch.MinutesToLimit,
		UpdatedAt:            ch.UpdatedAt,
	}
}
