package vehicle

import (
	"log/slog"
	"sync"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/ble"
)

// State represents the high-level lifecycle state of the vehicle.
type State string

const (
	StateUnknown  State = "unknown"
	StateAway     State = "away"
	StateAsleep   State = "asleep"
	StateAwake    State = "awake"
	StateCharging State = "charging"
)

// Snapshot is an immutable point-in-time view of the vehicle state,
// safe to read concurrently from MQTT, HTTP, and tests.
type Snapshot struct {
	State          State            `json:"state"`
	Presence       bool             `json:"presence"`
	Asleep         bool             `json:"asleep"`
	Locked         bool             `json:"locked"`
	ChargePortOpen bool             `json:"charge_port_open"`
	RSSI           int16            `json:"rssi"`
	Address        string           `json:"address,omitempty"`
	VCSECUpdatedAt time.Time        `json:"vcsec_updated_at,omitempty"`
	Charge         *ble.ChargeState `json:"charge,omitempty"`
	LastError      string           `json:"last_error,omitempty"`
	LastErrorAt    time.Time        `json:"last_error_at,omitempty"`
	UpdatedAt      time.Time        `json:"updated_at"`
}

// StateMachine tracks vehicle presence, sleep state, and charging state
// while strictly enforcing NO_WAKE_SKIP and avoiding the unlocked-in-garage trap.
type StateMachine struct {
	mu       sync.RWMutex
	snap     Snapshot
	logger   *slog.Logger
	onChange func(Snapshot)
	now      func() time.Time
}

// NewStateMachine initializes a StateMachine in StateUnknown.
func NewStateMachine(logger *slog.Logger) *StateMachine {
	if logger == nil {
		logger = slog.Default()
	}
	return &StateMachine{
		snap: Snapshot{
			State: StateUnknown,
		},
		logger: logger.With("component", "fsm"),
		now:    func() time.Time { return time.Now().UTC() },
	}
}

// SetOnChange registers a callback invoked whenever the snapshot is updated.
func (sm *StateMachine) SetOnChange(fn func(Snapshot)) {
	sm.mu.Lock()
	sm.onChange = fn
	sm.mu.Unlock()
}

// State returns the current high-level state.
func (sm *StateMachine) State() State {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.snap.State
}

// Snapshot returns a deep copy of the current vehicle snapshot.
func (sm *StateMachine) Snapshot() Snapshot {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return cloneSnapshot(sm.snap)
}

// ShouldPollInfotainment returns true ONLY when the vehicle is known to be Awake or Charging.
// This enforces the NO_WAKE_SKIP rule: Infotainment is NEVER polled while Asleep, Away, or Unknown.
func (sm *StateMachine) ShouldPollInfotainment() bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.snap.State == StateAwake || sm.snap.State == StateCharging
}

// ApplyVCSEC updates the state machine from a low-power VCSEC response.
// Importantly, Locked == false NEVER forces Awake: sleep state is strictly driven by VCSEC SleepStatus.
func (sm *StateMachine) ApplyVCSEC(st *ble.VCSECState) Snapshot {
	if st == nil {
		return sm.Snapshot()
	}

	sm.mu.Lock()
	prev := sm.snap.State
	now := sm.now()

	sm.snap.Presence = true
	sm.snap.Locked = st.Locked
	sm.snap.ChargePortOpen = st.ChargePortOpen
	sm.snap.RSSI = st.RSSI
	if st.Address != "" {
		sm.snap.Address = st.Address
	}
	if !st.UpdatedAt.IsZero() {
		sm.snap.VCSECUpdatedAt = st.UpdatedAt
	} else {
		sm.snap.VCSECUpdatedAt = now
	}
	sm.snap.LastError = ""
	sm.snap.UpdatedAt = now

	switch st.SleepStatus {
	case ble.SleepStatusAsleep:
		sm.snap.Asleep = true
		sm.snap.State = StateAsleep
	case ble.SleepStatusAwake:
		sm.snap.Asleep = false
		if sm.snap.State != StateCharging {
			sm.snap.State = StateAwake
		}
	default:
		// Keep previous sleep/awake classification if VCSEC returned unknown,
		// but never promote Unknown directly to Awake.
		if sm.snap.State == StateAway {
			sm.snap.State = StateUnknown
		}
	}

	next := sm.snap.State
	out := cloneSnapshot(sm.snap)
	cb := sm.onChange
	sm.mu.Unlock()

	if prev != next {
		sm.logger.Info("vehicle state transition",
			"from", prev,
			"to", next,
			"locked", out.Locked,
			"rssi", out.RSSI,
		)
	}
	if cb != nil {
		cb(out)
	}
	return out
}

// ApplyCharge updates the state machine from an Infotainment ChargeState response.
func (sm *StateMachine) ApplyCharge(ch *ble.ChargeState) Snapshot {
	if ch == nil {
		return sm.Snapshot()
	}

	sm.mu.Lock()
	prev := sm.snap.State
	now := sm.now()

	cp := *ch
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now
	}
	sm.snap.Charge = &cp
	sm.snap.ChargePortOpen = cp.ChargePortOpen
	sm.snap.LastError = ""
	sm.snap.UpdatedAt = now

	if cp.IsCharging {
		sm.snap.Asleep = false
		sm.snap.State = StateCharging
	} else if sm.snap.State == StateCharging {
		sm.snap.State = StateAwake
	}

	next := sm.snap.State
	out := cloneSnapshot(sm.snap)
	cb := sm.onChange
	sm.mu.Unlock()

	if prev != next {
		sm.logger.Info("vehicle state transition",
			"from", prev,
			"to", next,
			"charging_state", cp.ChargingState,
			"soc", cp.SoC,
		)
	}
	if cb != nil {
		cb(out)
	}
	return out
}

// ApplyAway marks the vehicle as out of BLE range.
func (sm *StateMachine) ApplyAway(err error) Snapshot {
	sm.mu.Lock()
	prev := sm.snap.State
	now := sm.now()

	sm.snap.Presence = false
	sm.snap.State = StateAway
	if err != nil {
		sm.snap.LastError = err.Error()
		sm.snap.LastErrorAt = now
	}
	sm.snap.UpdatedAt = now

	out := cloneSnapshot(sm.snap)
	cb := sm.onChange
	sm.mu.Unlock()

	if prev != StateAway {
		sm.logger.Info("vehicle state transition", "from", prev, "to", StateAway)
	}
	if cb != nil {
		cb(out)
	}
	return out
}

// RecordError stores a non-away BLE error without discarding the last known vehicle state.
func (sm *StateMachine) RecordError(err error) {
	if err == nil {
		return
	}
	sm.mu.Lock()
	now := sm.now()
	sm.snap.LastError = err.Error()
	sm.snap.LastErrorAt = now
	sm.snap.UpdatedAt = now
	sm.mu.Unlock()
}

func cloneSnapshot(s Snapshot) Snapshot {
	if s.Charge != nil {
		cp := *s.Charge
		s.Charge = &cp
	}
	return s
}
