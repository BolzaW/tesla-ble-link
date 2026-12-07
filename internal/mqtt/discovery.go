package mqtt

import (
	"encoding/json"
	"fmt"
	"strings"
)

// DiscoveryMessage represents a single Home Assistant MQTT Discovery config publication.
type DiscoveryMessage struct {
	Topic   string
	Payload []byte
}

type haDevice struct {
	Identifiers  []string `json:"identifiers"`
	Name         string   `json:"name"`
	Manufacturer string   `json:"manufacturer"`
	Model        string   `json:"model"`
	SWVersion    string   `json:"sw_version,omitempty"`
}

// BuildDiscoveryMessages builds all Home Assistant MQTT Auto-Discovery payloads for the vehicle.
func BuildDiscoveryMessages(t Topics, swVersion string) ([]DiscoveryMessage, error) {
	vinLower := strings.ToLower(t.VIN)
	shortVIN := t.VIN
	if len(shortVIN) > 6 {
		shortVIN = shortVIN[len(shortVIN)-6:]
	}

	dev := haDevice{
		Identifiers:  []string{"tesla_ble_link_" + vinLower},
		Name:         "Tesla " + shortVIN,
		Manufacturer: "Tesla",
		Model:        "tesla-ble-link BLE Gateway",
		SWVersion:    swVersion,
	}

	availTopic := t.Availability()
	vcsecTopic := t.StateVCSEC()
	chargeTopic := t.StateCharge()

	type spec struct {
		component string
		objectID  string
		cfg       map[string]any
	}

	base := func(objectID, name string) map[string]any {
		return map[string]any{
			"name":                  name,
			"unique_id":             fmt.Sprintf("tesla_ble_link_%s_%s", vinLower, objectID),
			"device":                dev,
			"availability_topic":    availTopic,
			"payload_available":     "online",
			"payload_not_available": "offline",
		}
	}

	merge := func(dst, extra map[string]any) map[string]any {
		for k, v := range extra {
			dst[k] = v
		}
		return dst
	}

	specs := []spec{
		// Binary sensors
		{
			component: "binary_sensor",
			objectID:  "presence",
			cfg: merge(base("presence", "Presence"), map[string]any{
				"state_topic":    vcsecTopic,
				"value_template": "{{ 'ON' if value_json.presence else 'OFF' }}",
				"device_class":   "presence",
			}),
		},
		{
			component: "binary_sensor",
			objectID:  "asleep",
			cfg: merge(base("asleep", "Asleep"), map[string]any{
				"state_topic":    vcsecTopic,
				"value_template": "{{ 'ON' if value_json.asleep else 'OFF' }}",
				"icon":           "mdi:sleep",
			}),
		},
		{
			component: "binary_sensor",
			objectID:  "locked",
			cfg: merge(base("locked", "Locked"), map[string]any{
				"state_topic":    vcsecTopic,
				"value_template": "{{ 'OFF' if value_json.locked else 'ON' }}",
				"device_class":   "lock",
			}),
		},
		{
			component: "binary_sensor",
			objectID:  "charge_port_door",
			cfg: merge(base("charge_port_door", "Charge Port Door"), map[string]any{
				"state_topic":    vcsecTopic,
				"value_template": "{{ 'ON' if value_json.charge_port_open else 'OFF' }}",
				"device_class":   "opening",
				"icon":           "mdi:ev-plug-tesla",
			}),
		},

		// Sensors
		{
			component: "sensor",
			objectID:  "vehicle_state",
			cfg: merge(base("vehicle_state", "Vehicle State"), map[string]any{
				"state_topic":    vcsecTopic,
				"value_template": "{{ value_json.state }}",
				"icon":           "mdi:car-electric",
			}),
		},
		{
			component: "sensor",
			objectID:  "rssi",
			cfg: merge(base("rssi", "BLE Signal"), map[string]any{
				"state_topic":         vcsecTopic,
				"value_template":      "{{ value_json.rssi }}",
				"device_class":        "signal_strength",
				"state_class":         "measurement",
				"unit_of_measurement": "dBm",
				"entity_category":     "diagnostic",
			}),
		},
		{
			component: "sensor",
			objectID:  "soc",
			cfg: merge(base("soc", "Battery Level"), map[string]any{
				"state_topic":         chargeTopic,
				"value_template":      "{{ value_json.soc }}",
				"device_class":        "battery",
				"state_class":         "measurement",
				"unit_of_measurement": "%",
			}),
		},
		{
			component: "sensor",
			objectID:  "charging_state",
			cfg: merge(base("charging_state", "Charging State"), map[string]any{
				"state_topic":    chargeTopic,
				"value_template": "{{ value_json.charging_state }}",
				"icon":           "mdi:ev-station",
			}),
		},
		{
			component: "sensor",
			objectID:  "charge_current",
			cfg: merge(base("charge_current", "Charge Current"), map[string]any{
				"state_topic":         chargeTopic,
				"value_template":      "{{ value_json.charge_amps }}",
				"device_class":        "current",
				"state_class":         "measurement",
				"unit_of_measurement": "A",
			}),
		},
		{
			component: "sensor",
			objectID:  "charge_limit",
			cfg: merge(base("charge_limit", "Charge Limit"), map[string]any{
				"state_topic":         chargeTopic,
				"value_template":      "{{ value_json.charge_limit_soc }}",
				"state_class":         "measurement",
				"unit_of_measurement": "%",
				"icon":                "mdi:battery-charging-80",
			}),
		},
		{
			component: "sensor",
			objectID:  "charger_power",
			cfg: merge(base("charger_power", "Charger Power"), map[string]any{
				"state_topic":         chargeTopic,
				"value_template":      "{{ value_json.charger_power_kw }}",
				"device_class":        "power",
				"state_class":         "measurement",
				"unit_of_measurement": "kW",
			}),
		},

		// Controls: switches
		{
			component: "switch",
			objectID:  "charge",
			cfg: merge(base("charge", "Charging"), map[string]any{
				"state_topic":    chargeTopic,
				"value_template": "{{ 'ON' if value_json.is_charging else 'OFF' }}",
				"command_topic":  t.Command("charge"),
				"payload_on":     "ON",
				"payload_off":    "OFF",
				"icon":           "mdi:ev-station",
			}),
		},
		{
			component: "switch",
			objectID:  "climate",
			cfg: merge(base("climate", "Climate"), map[string]any{
				"command_topic": t.Command("climate"),
				"payload_on":    "ON",
				"payload_off":   "OFF",
				"optimistic":    true,
				"icon":          "mdi:fan",
			}),
		},

		// Controls: lock
		{
			component: "lock",
			objectID:  "doors",
			cfg: merge(base("doors", "Doors"), map[string]any{
				"state_topic":    vcsecTopic,
				"value_template": "{{ 'LOCKED' if value_json.locked else 'UNLOCKED' }}",
				"command_topic":  t.Command("lock_control"),
				"payload_lock":   "LOCK",
				"payload_unlock": "UNLOCK",
				"state_locked":   "LOCKED",
				"state_unlocked": "UNLOCKED",
			}),
		},

		// Controls: numbers
		{
			component: "number",
			objectID:  "charge_amps",
			cfg: merge(base("charge_amps", "Charging Amps"), map[string]any{
				"state_topic":         chargeTopic,
				"value_template":      "{{ value_json.charge_current_request }}",
				"command_topic":       t.Command("set_amps"),
				"min":                 5,
				"max":                 32,
				"step":                1,
				"mode":                "slider",
				"unit_of_measurement": "A",
				"icon":                "mdi:current-ac",
			}),
		},
		{
			component: "number",
			objectID:  "charge_limit_control",
			cfg: merge(base("charge_limit_control", "Charge Limit Control"), map[string]any{
				"state_topic":         chargeTopic,
				"value_template":      "{{ value_json.charge_limit_soc }}",
				"command_topic":       t.Command("set_limit"),
				"min":                 50,
				"max":                 100,
				"step":                1,
				"mode":                "slider",
				"unit_of_measurement": "%",
				"icon":                "mdi:battery-charging-high",
			}),
		},

		// Controls: buttons
		{
			component: "button",
			objectID:  "wake",
			cfg: merge(base("wake", "Wake Vehicle"), map[string]any{
				"command_topic": t.Command("wake"),
				"payload_press": "PRESS",
				"icon":          "mdi:power",
			}),
		},
		{
			component: "button",
			objectID:  "open_charge_port",
			cfg: merge(base("open_charge_port", "Open Charge Port"), map[string]any{
				"command_topic": t.Command("charge_port_open"),
				"payload_press": "PRESS",
				"icon":          "mdi:ev-plug-tesla",
			}),
		},
		{
			component: "button",
			objectID:  "force_poll",
			cfg: merge(base("force_poll", "Force Poll"), map[string]any{
				"command_topic":   t.Command("force_poll"),
				"payload_press":   "PRESS",
				"icon":            "mdi:refresh",
				"entity_category": "diagnostic",
			}),
		},
	}

	msgs := make([]DiscoveryMessage, 0, len(specs))
	for _, s := range specs {
		b, err := json.Marshal(s.cfg)
		if err != nil {
			return nil, fmt.Errorf("marshal discovery %s/%s: %w", s.component, s.objectID, err)
		}
		msgs = append(msgs, DiscoveryMessage{
			Topic:   t.DiscoveryConfig(s.component, s.objectID),
			Payload: b,
		})
	}
	return msgs, nil
}
