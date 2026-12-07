package ble

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/teslamotors/vehicle-command/pkg/cache"
	vcble "github.com/teslamotors/vehicle-command/pkg/connector/ble"
	"github.com/teslamotors/vehicle-command/pkg/protocol"
	carserver "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	universal "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/universalmessage"
	"github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/vcsec"
	"github.com/teslamotors/vehicle-command/pkg/vehicle"
)

// Sentinel errors returned by Client implementations.
var (
	ErrMaxConnectionsExceeded = errors.New("vehicle BLE max connections exceeded")
	ErrVehicleAway            = errors.New("vehicle BLE beacon not found (away)")
	ErrVehicleAsleep          = errors.New("vehicle is asleep and auto-wake is disabled")
)

// SleepStatus represents the vehicle sleep status reported by VCSEC.
type SleepStatus string

const (
	SleepStatusUnknown SleepStatus = "unknown"
	SleepStatusAsleep  SleepStatus = "asleep"
	SleepStatusAwake   SleepStatus = "awake"
)

// VCSECState holds low-power status fields queried from VCSEC without waking Infotainment.
type VCSECState struct {
	SleepStatus    SleepStatus `json:"sleep_status"`
	Locked         bool        `json:"locked"`
	ChargePortOpen bool        `json:"charge_port_open"`
	RSSI           int16       `json:"rssi"`
	Address        string      `json:"address,omitempty"`
	Connectable    bool        `json:"connectable"`
	UpdatedAt      time.Time   `json:"updated_at"`
}

// ChargeState holds charging telemetry queried from Infotainment (Car Server).
type ChargeState struct {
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

// Action identifies a vehicle command supported over BLE.
type Action string

const (
	ActionWake           Action = "wake"
	ActionLock           Action = "lock"
	ActionUnlock         Action = "unlock"
	ActionChargeStart    Action = "charge_start"
	ActionChargeStop     Action = "charge_stop"
	ActionSetAmps        Action = "set_amps"
	ActionSetLimit       Action = "set_limit"
	ActionChargePortOpen Action = "charge_port_open"
	ActionClimateOn      Action = "climate_on"
	ActionClimateOff     Action = "climate_off"
)

// Command represents a single command to execute against the vehicle.
type Command struct {
	Action Action
	Value  int32
}

// RequiresInfotainment returns true if the command targets Infotainment (Car Server)
// and therefore requires the vehicle to be awake.
func (c Command) RequiresInfotainment() bool {
	switch c.Action {
	case ActionWake, ActionLock, ActionUnlock, ActionChargePortOpen:
		return false
	default:
		return true
	}
}

// Client abstracts Tesla BLE operations so the state machine, queue, and poller
// can be tested deterministically with mocks.
type Client interface {
	PollVCSEC(ctx context.Context) (*VCSECState, error)
	PollCharge(ctx context.Context) (*ChargeState, error)
	ExecuteCommand(ctx context.Context, cmd Command) error
	Close() error
}

// VehicleCommandClient implements Client using github.com/teslamotors/vehicle-command.
// It serializes BLE operations and releases the GATT link after IdleDisconnect so it
// never squats one of the vehicle's 3 BLE slots.
type VehicleCommandClient struct {
	cfg      AdapterConfig
	privKey  protocol.ECDHPrivateKey
	sessions *cache.SessionCache
	logger   *slog.Logger

	mu             sync.Mutex
	conn           *vcble.Connection
	car            *vehicle.Vehicle
	lastScan       *vcble.ScanResult
	vcsecReady     bool
	infotainmentOk bool
	idleTimer      *time.Timer
	closed         bool
}

// NewVehicleCommandClient creates a BLE client backed by teslamotors/vehicle-command.
func NewVehicleCommandClient(cfg AdapterConfig, privKey protocol.ECDHPrivateKey, logger *slog.Logger) (*VehicleCommandClient, error) {
	if cfg.VIN == "" {
		return nil, errors.New("ble: VIN is required")
	}
	if privKey == nil {
		return nil, errors.New("ble: private key is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	if err := InitAdapter(cfg.Adapter); err != nil {
		return nil, err
	}
	return &VehicleCommandClient{
		cfg:      cfg,
		privKey:  privKey,
		sessions: cache.New(0),
		logger:   logger.With("component", "ble", "vin", cfg.VIN),
	}, nil
}

// PollVCSEC queries VCSEC (sleep status, locks, charge port) without waking Infotainment.
func (c *VehicleCommandClient) PollVCSEC(ctx context.Context) (*VCSECState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil, errors.New("ble client is closed")
	}
	c.stopIdleTimerLocked()
	defer c.scheduleIdleDisconnectLocked()

	if err := c.ensureConnectedLocked(ctx); err != nil {
		return nil, err
	}
	if err := c.ensureSessionLocked(ctx, universal.Domain_DOMAIN_VEHICLE_SECURITY); err != nil {
		c.disconnectLocked()
		return nil, err
	}

	status, err := c.car.BodyControllerState(ctx)
	if err != nil {
		c.disconnectLocked()
		return nil, fmt.Errorf("vcsec BodyControllerState: %w", err)
	}

	state := &VCSECState{
		SleepStatus: mapSleepStatus(status.GetVehicleSleepStatus()),
		Locked:      status.GetVehicleLockState() == vcsec.VehicleLockState_E_VEHICLELOCKSTATE_LOCKED,
		UpdatedAt:   time.Now().UTC(),
	}
	if cs := status.GetClosureStatuses(); cs != nil {
		state.ChargePortOpen = cs.GetChargePort() == vcsec.ClosureState_E_CLOSURESTATE_OPEN
	}
	if c.lastScan != nil {
		state.RSSI = c.lastScan.RSSI
		state.Address = c.lastScan.Address
		state.Connectable = c.lastScan.Connectable
	}
	return state, nil
}

// PollCharge queries Infotainment for charge telemetry. Callers MUST ensure the vehicle
// is awake before calling PollCharge to avoid waking a sleeping vehicle.
func (c *VehicleCommandClient) PollCharge(ctx context.Context) (*ChargeState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil, errors.New("ble client is closed")
	}
	c.stopIdleTimerLocked()
	defer c.scheduleIdleDisconnectLocked()

	if err := c.ensureConnectedLocked(ctx); err != nil {
		return nil, err
	}
	if err := c.ensureSessionLocked(ctx, universal.Domain_DOMAIN_INFOTAINMENT); err != nil {
		c.disconnectLocked()
		return nil, err
	}

	data, err := c.car.GetState(ctx, vehicle.StateCategoryCharge)
	if err != nil {
		c.disconnectLocked()
		return nil, fmt.Errorf("infotainment GetState(Charge): %w", err)
	}
	cs := data.GetChargeState()
	if cs == nil {
		return nil, errors.New("infotainment returned empty ChargeState")
	}

	chargingState, isCharging := mapChargingState(cs.GetChargingState())
	powerKW := float64(cs.GetChargerPower())
	if powerKW == 0 && cs.GetChargerVoltage() > 0 && cs.GetChargerActualCurrent() > 0 {
		powerKW = float64(cs.GetChargerVoltage()*cs.GetChargerActualCurrent()) / 1000.0
	}

	return &ChargeState{
		SoC:                  cs.GetBatteryLevel(),
		ChargingState:        chargingState,
		IsCharging:           isCharging,
		ChargeAmps:           cs.GetChargerActualCurrent(),
		ChargeCurrentRequest: cs.GetChargeCurrentRequest(),
		ChargeLimitSoC:       cs.GetChargeLimitSoc(),
		ChargerVoltage:       cs.GetChargerVoltage(),
		ChargerPowerKW:       powerKW,
		ChargePortOpen:       cs.GetChargePortDoorOpen(),
		MinutesToLimit:       cs.GetMinutesToChargeLimit(),
		UpdatedAt:            time.Now().UTC(),
	}, nil
}

// ExecuteCommand executes a single VCSEC or Infotainment command over BLE.
func (c *VehicleCommandClient) ExecuteCommand(ctx context.Context, cmd Command) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return errors.New("ble client is closed")
	}
	c.stopIdleTimerLocked()
	defer c.scheduleIdleDisconnectLocked()

	if err := c.ensureConnectedLocked(ctx); err != nil {
		return err
	}

	domain := universal.Domain_DOMAIN_VEHICLE_SECURITY
	if cmd.RequiresInfotainment() {
		domain = universal.Domain_DOMAIN_INFOTAINMENT
	}
	if err := c.ensureSessionLocked(ctx, domain); err != nil {
		c.disconnectLocked()
		return err
	}

	var err error
	switch cmd.Action {
	case ActionWake:
		err = c.car.Wakeup(ctx)
	case ActionLock:
		err = c.car.Lock(ctx)
	case ActionUnlock:
		err = c.car.Unlock(ctx)
	case ActionChargeStart:
		err = c.car.ChargeStart(ctx)
	case ActionChargeStop:
		err = c.car.ChargeStop(ctx)
	case ActionSetAmps:
		err = c.car.SetChargingAmps(ctx, cmd.Value)
	case ActionSetLimit:
		err = c.car.ChangeChargeLimit(ctx, cmd.Value)
	case ActionChargePortOpen:
		err = c.car.ChargePortOpen(ctx)
	case ActionClimateOn:
		err = c.car.ClimateOn(ctx)
	case ActionClimateOff:
		err = c.car.ClimateOff(ctx)
	default:
		return fmt.Errorf("unsupported command action %q", cmd.Action)
	}

	if err != nil {
		c.disconnectLocked()
		return fmt.Errorf("command %s: %w", cmd.Action, err)
	}
	return nil
}

// Close disconnects any active BLE link and closes the HCI adapter.
func (c *VehicleCommandClient) Close() error {
	c.mu.Lock()
	c.closed = true
	c.stopIdleTimerLocked()
	c.disconnectLocked()
	c.mu.Unlock()
	return CloseAdapter()
}

func (c *VehicleCommandClient) ensureConnectedLocked(ctx context.Context) error {
	if c.car != nil && c.conn != nil {
		return nil
	}

	scanRes, err := vcble.ScanVehicleBeacon(ctx, c.cfg.VIN)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return fmt.Errorf("%w: %v", ErrVehicleAway, err)
		}
		return fmt.Errorf("scan beacon: %w", err)
	}
	c.lastScan = scanRes
	if !scanRes.Connectable {
		return ErrMaxConnectionsExceeded
	}

	conn, err := vcble.NewConnectionFromScanResult(ctx, c.cfg.VIN, scanRes)
	if err != nil {
		if errors.Is(err, vcble.ErrMaxConnectionsExceeded) {
			return ErrMaxConnectionsExceeded
		}
		return fmt.Errorf("dial BLE %s: %w", scanRes.Address, err)
	}

	car, err := vehicle.NewVehicle(conn, c.privKey, c.sessions)
	if err != nil {
		conn.Close()
		return fmt.Errorf("new vehicle: %w", err)
	}
	if err := car.Connect(ctx); err != nil {
		conn.Close()
		return fmt.Errorf("vehicle connect: %w", err)
	}

	c.conn = conn
	c.car = car
	c.vcsecReady = false
	c.infotainmentOk = false
	c.logger.Debug("BLE GATT connected", "address", scanRes.Address, "rssi", scanRes.RSSI)
	return nil
}

func (c *VehicleCommandClient) ensureSessionLocked(ctx context.Context, domain universal.Domain) error {
	if domain == universal.Domain_DOMAIN_VEHICLE_SECURITY && c.vcsecReady {
		return nil
	}
	if domain == universal.Domain_DOMAIN_INFOTAINMENT && c.infotainmentOk {
		return nil
	}

	if err := c.car.StartSession(ctx, []universal.Domain{domain}); err != nil {
		return fmt.Errorf("start session %s: %w", domain.String(), err)
	}
	c.car.UpdateCachedSessions(c.sessions)
	if domain == universal.Domain_DOMAIN_VEHICLE_SECURITY {
		c.vcsecReady = true
	} else if domain == universal.Domain_DOMAIN_INFOTAINMENT {
		c.infotainmentOk = true
	}
	return nil
}

func (c *VehicleCommandClient) disconnectLocked() {
	if c.car != nil {
		c.car.UpdateCachedSessions(c.sessions)
		c.car.Disconnect()
		c.car = nil
	}
	if c.conn != nil {
		c.conn.Close()
		c.conn = nil
	}
	c.vcsecReady = false
	c.infotainmentOk = false
}

func (c *VehicleCommandClient) stopIdleTimerLocked() {
	if c.idleTimer != nil {
		c.idleTimer.Stop()
		c.idleTimer = nil
	}
}

func (c *VehicleCommandClient) scheduleIdleDisconnectLocked() {
	if c.closed || c.conn == nil {
		return
	}
	if c.cfg.IdleDisconnect <= 0 {
		c.disconnectLocked()
		return
	}
	c.idleTimer = time.AfterFunc(c.cfg.IdleDisconnect, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.conn != nil {
			c.logger.Debug("releasing idle BLE connection slot")
			c.disconnectLocked()
		}
	})
}

func mapSleepStatus(s vcsec.VehicleSleepStatus_E) SleepStatus {
	switch s {
	case vcsec.VehicleSleepStatus_E_VEHICLE_SLEEP_STATUS_ASLEEP:
		return SleepStatusAsleep
	case vcsec.VehicleSleepStatus_E_VEHICLE_SLEEP_STATUS_AWAKE:
		return SleepStatusAwake
	default:
		return SleepStatusUnknown
	}
}

func mapChargingState(cs *carserver.ChargeState_ChargingState) (string, bool) {
	if cs == nil {
		return "Unknown", false
	}
	switch cs.GetType().(type) {
	case *carserver.ChargeState_ChargingState_Disconnected:
		return "Disconnected", false
	case *carserver.ChargeState_ChargingState_NoPower:
		return "NoPower", false
	case *carserver.ChargeState_ChargingState_Starting:
		return "Starting", true
	case *carserver.ChargeState_ChargingState_Charging:
		return "Charging", true
	case *carserver.ChargeState_ChargingState_Complete:
		return "Complete", false
	case *carserver.ChargeState_ChargingState_Stopped:
		return "Stopped", false
	case *carserver.ChargeState_ChargingState_Calibrating:
		return "Calibrating", true
	default:
		return "Unknown", false
	}
}
