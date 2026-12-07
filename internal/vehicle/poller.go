package vehicle

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/ble"
)

// PollerConfig holds scheduling and safety settings for the differential poller.
type PollerConfig struct {
	VCSECInterval        time.Duration
	InfotainmentInterval time.Duration
	ChargingInterval     time.Duration
	AwayInterval         time.Duration
	CommandTimeout       time.Duration
	WakeOnCommand        bool
}

// Controller coordinates the BLE client, vehicle StateMachine, CommandQueue,
// exponential backoff, and differential VCSEC vs Infotainment polling.
type Controller struct {
	client    ble.Client
	fsm       *StateMachine
	queue     *CommandQueue
	backoff   *Backoff
	cfg       PollerConfig
	logger    *slog.Logger
	forcePoll chan struct{}
}

// NewController constructs a Controller with the given BLE client and settings.
func NewController(client ble.Client, cfg PollerConfig, logger *slog.Logger) *Controller {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.VCSECInterval <= 0 {
		cfg.VCSECInterval = 60 * time.Second
	}
	if cfg.InfotainmentInterval <= 0 {
		cfg.InfotainmentInterval = 60 * time.Second
	}
	if cfg.ChargingInterval <= 0 {
		cfg.ChargingInterval = 20 * time.Second
	}
	if cfg.AwayInterval <= 0 {
		cfg.AwayInterval = 120 * time.Second
	}
	if cfg.CommandTimeout <= 0 {
		cfg.CommandTimeout = 10 * time.Second
	}
	return &Controller{
		client:    client,
		fsm:       NewStateMachine(logger),
		queue:     NewCommandQueue(32),
		backoff:   NewBackoff(),
		cfg:       cfg,
		logger:    logger.With("component", "poller"),
		forcePoll: make(chan struct{}, 1),
	}
}

// StateMachine returns the underlying vehicle state machine.
func (c *Controller) StateMachine() *StateMachine {
	return c.fsm
}

// Snapshot returns the latest cached vehicle state without touching BLE.
func (c *Controller) Snapshot() Snapshot {
	return c.fsm.Snapshot()
}

// EnqueueCommand submits a command to the serialized queue and returns a channel
// that will receive the command execution error (or nil on success).
func (c *Controller) EnqueueCommand(cmd ble.Command) (<-chan error, error) {
	return c.queue.Enqueue(cmd)
}

// ForcePoll requests an immediate VCSEC poll (and Infotainment poll if awake).
func (c *Controller) ForcePoll() {
	select {
	case c.forcePoll <- struct{}{}:
	default:
	}
}

// Run executes the single-threaded BLE scheduling loop until ctx is canceled.
func (c *Controller) Run(ctx context.Context) error {
	defer c.queue.DrainWithError(context.Canceled)

	// Immediate initial VCSEC poll at startup (never wakes infotainment).
	c.pollVCSEC(ctx)
	if c.fsm.ShouldPollInfotainment() {
		c.pollCharge(ctx)
	}

	vcsecTimer := time.NewTimer(c.nextVCSECDelay())
	defer vcsecTimer.Stop()

	infoTimer := time.NewTimer(c.nextInfotainmentDelay())
	defer infoTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case <-c.queue.Notify():
			c.drainQueue(ctx)
			resetTimer(vcsecTimer, c.nextVCSECDelay())
			resetTimer(infoTimer, c.nextInfotainmentDelay())

		case <-c.forcePoll:
			c.pollVCSEC(ctx)
			if c.fsm.ShouldPollInfotainment() {
				c.pollCharge(ctx)
			}
			resetTimer(vcsecTimer, c.nextVCSECDelay())
			resetTimer(infoTimer, c.nextInfotainmentDelay())

		case <-vcsecTimer.C:
			c.pollVCSEC(ctx)
			resetTimer(vcsecTimer, c.nextVCSECDelay())
			// If we just transitioned from Asleep/Unknown to Awake, trigger an Infotainment poll soon.
			if c.fsm.ShouldPollInfotainment() {
				c.pollCharge(ctx)
				resetTimer(infoTimer, c.nextInfotainmentDelay())
			}

		case <-infoTimer.C:
			if c.fsm.ShouldPollInfotainment() {
				c.pollCharge(ctx)
			}
			resetTimer(infoTimer, c.nextInfotainmentDelay())
		}
	}
}

func (c *Controller) drainQueue(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		item := c.queue.Pop()
		if item == nil {
			return
		}
		err := c.executeOne(ctx, item.Cmd)
		item.Resolve(err)
	}
}

func (c *Controller) executeOne(ctx context.Context, cmd ble.Command) error {
	// NO_WAKE_SKIP guard: fast-reject Infotainment commands when Asleep and wake_on_command is false.
	if cmd.RequiresInfotainment() && c.fsm.State() == StateAsleep && !c.cfg.WakeOnCommand {
		c.logger.Warn("rejecting infotainment command while vehicle is asleep (NO_WAKE_SKIP)",
			"action", cmd.Action,
		)
		return ble.ErrVehicleAsleep
	}

	if rem := c.backoff.Remaining(); rem > 0 {
		c.logger.Warn("BLE in anti-lockout backoff, delaying command",
			"action", cmd.Action,
			"backoff_remaining", rem.Round(time.Millisecond),
		)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(rem):
		}
	}

	// If wake_on_command is enabled and the car is asleep, wake it first.
	if cmd.RequiresInfotainment() && c.fsm.State() == StateAsleep && c.cfg.WakeOnCommand {
		c.logger.Info("waking vehicle before executing infotainment command", "action", cmd.Action)
		wakeCtx, cancel := context.WithTimeout(ctx, c.cfg.CommandTimeout)
		err := c.client.ExecuteCommand(wakeCtx, ble.Command{Action: ble.ActionWake})
		cancel()
		if err != nil {
			c.handleBLEError("wake", err)
			return err
		}
		c.backoff.Reset()
	}

	cmdCtx, cancel := context.WithTimeout(ctx, c.cfg.CommandTimeout)
	err := c.client.ExecuteCommand(cmdCtx, cmd)
	cancel()
	if err != nil {
		c.handleBLEError(string(cmd.Action), err)
		return err
	}

	c.backoff.Reset()
	c.logger.Info("BLE command executed", "action", cmd.Action, "value", cmd.Value)

	// Refresh relevant state immediately after a successful command.
	if cmd.Action == ble.ActionWake || !cmd.RequiresInfotainment() {
		c.pollVCSEC(ctx)
	}
	if cmd.RequiresInfotainment() || (cmd.Action == ble.ActionWake && c.fsm.ShouldPollInfotainment()) {
		c.pollCharge(ctx)
	}
	return nil
}

func (c *Controller) pollVCSEC(ctx context.Context) {
	if rem := c.backoff.Remaining(); rem > 0 {
		c.logger.Debug("skipping VCSEC poll during BLE backoff", "remaining", rem.Round(time.Millisecond))
		return
	}

	pollCtx, cancel := context.WithTimeout(ctx, c.cfg.CommandTimeout)
	st, err := c.client.PollVCSEC(pollCtx)
	cancel()
	if err != nil {
		c.handleBLEError("poll_vcsec", err)
		return
	}

	c.backoff.Reset()
	c.fsm.ApplyVCSEC(st)
}

func (c *Controller) pollCharge(ctx context.Context) {
	// Double-check NO_WAKE_SKIP right before touching Infotainment.
	if !c.fsm.ShouldPollInfotainment() {
		return
	}
	if rem := c.backoff.Remaining(); rem > 0 {
		c.logger.Debug("skipping Infotainment poll during BLE backoff", "remaining", rem.Round(time.Millisecond))
		return
	}

	pollCtx, cancel := context.WithTimeout(ctx, c.cfg.CommandTimeout)
	ch, err := c.client.PollCharge(pollCtx)
	cancel()
	if err != nil {
		c.handleBLEError("poll_charge", err)
		return
	}

	c.backoff.Reset()
	c.fsm.ApplyCharge(ch)
}

func (c *Controller) handleBLEError(op string, err error) {
	delay := c.backoff.RecordFailure()
	if errors.Is(err, ble.ErrVehicleAway) {
		c.fsm.ApplyAway(err)
		c.logger.Debug("vehicle away during BLE op", "op", op, "backoff", delay)
		return
	}
	c.fsm.RecordError(err)
	if errors.Is(err, ble.ErrMaxConnectionsExceeded) {
		c.logger.Warn("vehicle BLE connection slots full (3/3), backing off",
			"op", op,
			"backoff", delay,
			"failures", c.backoff.Failures(),
		)
		return
	}
	c.logger.Warn("BLE operation failed",
		"op", op,
		"error", err,
		"backoff", delay,
		"failures", c.backoff.Failures(),
	)
}

func (c *Controller) nextVCSECDelay() time.Duration {
	var base time.Duration
	switch c.fsm.State() {
	case StateAway, StateUnknown:
		base = c.cfg.AwayInterval
	default:
		base = c.cfg.VCSECInterval
	}
	if rem := c.backoff.Remaining(); rem > base {
		return rem
	}
	return base
}

func (c *Controller) nextInfotainmentDelay() time.Duration {
	var base time.Duration
	switch c.fsm.State() {
	case StateCharging:
		base = c.cfg.ChargingInterval
	default:
		base = c.cfg.InfotainmentInterval
	}
	if rem := c.backoff.Remaining(); rem > base {
		return rem
	}
	return base
}

func resetTimer(t *time.Timer, d time.Duration) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	t.Reset(d)
}
