package ble

import (
	"fmt"
	"time"

	vcble "github.com/teslamotors/vehicle-command/pkg/connector/ble"
)

// AdapterConfig holds the BLE transport settings for a vehicle.
type AdapterConfig struct {
	VIN            string
	Adapter        string
	PrivateKeyPath string
	CommandTimeout time.Duration
	IdleDisconnect time.Duration
}

// InitAdapter initializes the specified Linux HCI adapter (e.g. "hci0", "hci1").
func InitAdapter(adapter string) error {
	if adapter == "" {
		return nil
	}
	if err := vcble.InitAdapterWithID(adapter); err != nil {
		if vcble.IsAdapterError(err) {
			return fmt.Errorf("%s", vcble.AdapterErrorHelpMessage(err))
		}
		return fmt.Errorf("init BLE adapter %q: %w", adapter, err)
	}
	return nil
}

// CloseAdapter stops and releases the initialized HCI adapter.
func CloseAdapter() error {
	return vcble.CloseAdapter()
}
