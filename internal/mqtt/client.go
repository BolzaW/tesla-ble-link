package mqtt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/BolzaW/tesla-ble-link/internal/ble"
	"github.com/BolzaW/tesla-ble-link/internal/config"
	"github.com/BolzaW/tesla-ble-link/internal/vehicle"
)

// ErrUnlockDisabled is returned when an MQTT unlock command is received while allow_unlock is false.
var ErrUnlockDisabled = errors.New("unlock command is disabled by configuration (mqtt.allow_unlock = false)")

// CommandDispatcher is implemented by *vehicle.Controller.
type CommandDispatcher interface {
	EnqueueCommand(cmd ble.Command) (<-chan error, error)
	ForcePoll()
}

// Publisher abstracts MQTT message publication for testing.
type Publisher interface {
	Publish(topic string, qos byte, retained bool, payload []byte) error
}

// ParsedCommand represents a decoded MQTT command action.
type ParsedCommand struct {
	ForcePoll bool
	Command   ble.Command
}

// ParseCommand parses an MQTT command subtopic (e.g. "set_amps", "charge", "lock_control")
// and its payload into a validated ParsedCommand.
func ParseCommand(actionName, payload string, allowUnlock bool) (*ParsedCommand, error) {
	act := strings.ToLower(strings.TrimSpace(actionName))
	val := strings.TrimSpace(payload)
	valUpper := strings.ToUpper(val)

	switch act {
	case "force_poll":
		return &ParsedCommand{ForcePoll: true}, nil
	case "wake":
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionWake}}, nil
	case "lock":
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionLock}}, nil
	case "unlock":
		if !allowUnlock {
			return nil, ErrUnlockDisabled
		}
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionUnlock}}, nil
	case "lock_control":
		switch valUpper {
		case "LOCK", "1", "TRUE":
			return &ParsedCommand{Command: ble.Command{Action: ble.ActionLock}}, nil
		case "UNLOCK", "0", "FALSE":
			if !allowUnlock {
				return nil, ErrUnlockDisabled
			}
			return &ParsedCommand{Command: ble.Command{Action: ble.ActionUnlock}}, nil
		default:
			return nil, fmt.Errorf("invalid lock_control payload %q (expected LOCK or UNLOCK)", val)
		}
	case "charge_start":
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionChargeStart}}, nil
	case "charge_stop":
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionChargeStop}}, nil
	case "charge":
		switch valUpper {
		case "ON", "START", "1", "TRUE":
			return &ParsedCommand{Command: ble.Command{Action: ble.ActionChargeStart}}, nil
		case "OFF", "STOP", "0", "FALSE":
			return &ParsedCommand{Command: ble.Command{Action: ble.ActionChargeStop}}, nil
		default:
			return nil, fmt.Errorf("invalid charge payload %q (expected ON or OFF)", val)
		}
	case "climate_on":
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionClimateOn}}, nil
	case "climate_off":
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionClimateOff}}, nil
	case "climate":
		switch valUpper {
		case "ON", "1", "TRUE":
			return &ParsedCommand{Command: ble.Command{Action: ble.ActionClimateOn}}, nil
		case "OFF", "0", "FALSE":
			return &ParsedCommand{Command: ble.Command{Action: ble.ActionClimateOff}}, nil
		default:
			return nil, fmt.Errorf("invalid climate payload %q (expected ON or OFF)", val)
		}
	case "charge_port_open":
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionChargePortOpen}}, nil
	case "set_amps":
		amps, err := parseBoundedInt(val, 5, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid set_amps payload %q: %w", val, err)
		}
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionSetAmps, Value: amps}}, nil
	case "set_limit":
		limit, err := parseBoundedInt(val, 50, 100)
		if err != nil {
			return nil, fmt.Errorf("invalid set_limit payload %q: %w", val, err)
		}
		return &ParsedCommand{Command: ble.Command{Action: ble.ActionSetLimit, Value: limit}}, nil
	default:
		return nil, fmt.Errorf("unsupported command %q", act)
	}
}

func parseBoundedInt(raw string, minVal, maxVal int32) (int32, error) {
	// Accept integer or float strings (e.g. "16" or "16.0" from Home Assistant number entities).
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("must be a number between %d and %d", minVal, maxVal)
	}
	v := int32(f)
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("out of range [%d..%d]", minVal, maxVal)
	}
	return v, nil
}

// Client manages the MQTT connection, Home Assistant Auto-Discovery,
// state publication, and inbound command routing.
type Client struct {
	cfg        config.MQTTConfig
	topics     Topics
	swVersion  string
	dispatcher CommandDispatcher
	logger     *slog.Logger
	pahoClient paho.Client
}

// NewClient configures a new MQTT bridge client (call Connect to start).
func NewClient(cfg config.MQTTConfig, vin, swVersion string, dispatcher CommandDispatcher, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	topics := NewTopics(cfg.BaseTopic, vin, cfg.HADiscoveryPrefix)
	c := &Client{
		cfg:        cfg,
		topics:     topics,
		swVersion:  swVersion,
		dispatcher: dispatcher,
		logger:     logger.With("component", "mqtt", "vin", topics.VIN),
	}

	opts := paho.NewClientOptions().
		AddBroker(cfg.Broker).
		SetClientID("tesla-ble-link-" + strings.ToLower(topics.VIN)).
		SetCleanSession(true).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(5 * time.Second).
		SetKeepAlive(30 * time.Second).
		SetWill(topics.Availability(), "offline", 1, true).
		SetOnConnectHandler(c.onConnect).
		SetConnectionLostHandler(func(_ paho.Client, err error) {
			c.logger.Warn("MQTT connection lost", "error", err)
		})

	if cfg.Username != "" {
		opts.SetUsername(cfg.Username)
		opts.SetPassword(cfg.Password)
	}

	c.pahoClient = paho.NewClient(opts)
	return c
}

// Connect establishes the initial connection to the MQTT broker.
func (c *Client) Connect(ctx context.Context) error {
	tok := c.pahoClient.Connect()
	select {
	case <-tok.Done():
		if err := tok.Error(); err != nil {
			return fmt.Errorf("mqtt connect %s: %w", c.cfg.Broker, err)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// IsConnected reports whether the MQTT broker link is currently active.
func (c *Client) IsConnected() bool {
	return c.pahoClient != nil && c.pahoClient.IsConnectionOpen()
}

// Close publishes offline availability and cleanly disconnects from the broker.
func (c *Client) Close() {
	if c.pahoClient == nil {
		return
	}
	if c.pahoClient.IsConnectionOpen() {
		tok := c.pahoClient.Publish(c.topics.Availability(), 1, true, "offline")
		tok.WaitTimeout(2 * time.Second)
	}
	c.pahoClient.Disconnect(500)
}

// Publish implements Publisher on top of paho.Client.
func (c *Client) Publish(topic string, qos byte, retained bool, payload []byte) error {
	if !c.IsConnected() {
		return errors.New("mqtt client not connected")
	}
	tok := c.pahoClient.Publish(topic, qos, retained, payload)
	if !tok.WaitTimeout(5 * time.Second) {
		return fmt.Errorf("mqtt publish timeout on %s", topic)
	}
	return tok.Error()
}

// PublishSnapshot publishes the latest VCSEC and (if available) Charge snapshots.
func (c *Client) PublishSnapshot(snap vehicle.Snapshot) {
	if !c.IsConnected() {
		return
	}
	if err := PublishSnapshotTo(c, c.topics, snap); err != nil {
		c.logger.Warn("failed to publish state snapshot", "error", err)
	}
}

// PublishSnapshotTo serializes and publishes VCSEC and Charge payloads via pub.
func PublishSnapshotTo(pub Publisher, topics Topics, snap vehicle.Snapshot) error {
	vcsecPayload := BuildVCSECPayload(snap)
	vcsecBytes, err := json.Marshal(vcsecPayload)
	if err != nil {
		return fmt.Errorf("marshal vcsec payload: %w", err)
	}
	if err := pub.Publish(topics.StateVCSEC(), 0, true, vcsecBytes); err != nil {
		return err
	}

	if snap.Charge != nil {
		chargePayload := BuildChargePayload(snap.Charge)
		chargeBytes, err := json.Marshal(chargePayload)
		if err != nil {
			return fmt.Errorf("marshal charge payload: %w", err)
		}
		if err := pub.Publish(topics.StateCharge(), 0, true, chargeBytes); err != nil {
			return err
		}
	}
	return nil
}

// PublishDiscoveryTo publishes all Home Assistant Auto-Discovery configs via pub.
func PublishDiscoveryTo(pub Publisher, topics Topics, swVersion string) error {
	msgs, err := BuildDiscoveryMessages(topics, swVersion)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		if err := pub.Publish(m.Topic, 1, true, m.Payload); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) onConnect(_ paho.Client) {
	c.logger.Info("MQTT connected", "broker", c.cfg.Broker)

	if err := c.Publish(c.topics.Availability(), 1, true, []byte("online")); err != nil {
		c.logger.Warn("failed to publish online availability", "error", err)
	}

	if c.cfg.HADiscovery {
		if err := PublishDiscoveryTo(c, c.topics, c.swVersion); err != nil {
			c.logger.Warn("failed to publish HA discovery configs", "error", err)
		} else {
			c.logger.Info("published Home Assistant MQTT Auto-Discovery configs",
				"prefix", c.topics.HADiscoveryPrefix,
			)
		}
	}

	cmdTopic := c.topics.CommandWildcard()
	tok := c.pahoClient.Subscribe(cmdTopic, 1, c.handleCommandMessage)
	if !tok.WaitTimeout(5 * time.Second) || tok.Error() != nil {
		c.logger.Error("failed to subscribe to command topic",
			"topic", cmdTopic,
			"error", tok.Error(),
		)
		return
	}
	c.logger.Info("subscribed to MQTT command topic", "topic", cmdTopic)
}

func (c *Client) handleCommandMessage(_ paho.Client, msg paho.Message) {
	parts := strings.Split(msg.Topic(), "/")
	if len(parts) == 0 {
		return
	}
	actionName := parts[len(parts)-1]
	payload := string(msg.Payload())

	c.HandleCommand(actionName, payload)
}

// HandleCommand parses and dispatches a single inbound command action.
func (c *Client) HandleCommand(actionName, payload string) {
	parsed, err := ParseCommand(actionName, payload, c.cfg.AllowUnlock)
	if err != nil {
		c.logger.Warn("rejected MQTT command",
			"action", actionName,
			"payload", payload,
			"error", err,
		)
		return
	}

	if c.dispatcher == nil {
		return
	}

	if parsed.ForcePoll {
		c.logger.Info("MQTT force_poll requested")
		c.dispatcher.ForcePoll()
		return
	}

	resCh, err := c.dispatcher.EnqueueCommand(parsed.Command)
	if err != nil {
		c.logger.Warn("failed to enqueue MQTT command",
			"action", parsed.Command.Action,
			"error", err,
		)
		return
	}

	go func(cmd ble.Command) {
		if err := <-resCh; err != nil {
			c.logger.Warn("MQTT command execution failed",
				"action", cmd.Action,
				"value", cmd.Value,
				"error", err,
			)
		}
	}(parsed.Command)
}
