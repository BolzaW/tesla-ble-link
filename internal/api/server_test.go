package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/ble"
	"github.com/BolzaW/tesla-ble-link/internal/vehicle"
)

type fakeStatusProvider struct {
	snap vehicle.Snapshot
}

func (f fakeStatusProvider) Snapshot() vehicle.Snapshot { return f.snap }

type fakeHealthProvider struct {
	connected bool
}

func (f fakeHealthProvider) IsConnected() bool { return f.connected }

func TestHealthEndpoint(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	snap := vehicle.Snapshot{
		State:    vehicle.StateAsleep,
		Presence: true,
		Asleep:   true,
	}

	t.Run("healthy when MQTT connected", func(t *testing.T) {
		srv := NewServer(
			Config{Listen: "127.0.0.1:0", VIN: "LRW3E7FA1MC123456", Adapter: "hci0", Version: "0.9.0"},
			fakeStatusProvider{snap: snap},
			fakeHealthProvider{connected: true},
			logger,
		)
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", rec.Code)
		}
		var body healthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode json: %v", err)
		}
		if body.Status != "ok" || !body.MQTTConnected || body.VehicleState != vehicle.StateAsleep {
			t.Errorf("unexpected health payload: %+v", body)
		}
	})

	t.Run("degraded 503 when MQTT disconnected", func(t *testing.T) {
		srv := NewServer(
			Config{Listen: "127.0.0.1:0", VIN: "LRW3E7FA1MC123456", Adapter: "hci0", Version: "0.9.0"},
			fakeStatusProvider{snap: snap},
			fakeHealthProvider{connected: false},
			logger,
		)
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
		var body healthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode json: %v", err)
		}
		if body.Status != "degraded" || body.MQTTConnected {
			t.Errorf("unexpected degraded payload: %+v", body)
		}
	})

	t.Run("rejects POST with 405", func(t *testing.T) {
		srv := NewServer(Config{}, fakeStatusProvider{}, fakeHealthProvider{connected: true}, logger)
		req := httptest.NewRequest(http.MethodPost, "/health", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405, got %d", rec.Code)
		}
	})
}

func TestStatusEndpoint(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Date(2026, 12, 7, 20, 45, 0, 0, time.UTC)
	snap := vehicle.Snapshot{
		State:          vehicle.StateCharging,
		Presence:       true,
		Asleep:         false,
		Locked:         true,
		ChargePortOpen: true,
		RSSI:           -46,
		Charge: &ble.ChargeState{
			SoC:            68,
			ChargingState:  "Charging",
			IsCharging:     true,
			ChargeAmps:     16,
			ChargeLimitSoC: 80,
			ChargerPowerKW: 3.68,
			UpdatedAt:      now,
		},
		UpdatedAt: now,
	}

	srv := NewServer(
		Config{Listen: "127.0.0.1:0", VIN: "LRW3E7FA1MC123456", Adapter: "hci0", Version: "0.9.0"},
		fakeStatusProvider{snap: snap},
		fakeHealthProvider{connected: true},
		logger,
	)

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	var body statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if body.VIN != "LRW3E7FA1MC123456" || body.Vehicle.State != vehicle.StateCharging {
		t.Errorf("unexpected status payload: %+v", body)
	}
	if body.Vehicle.Charge == nil || body.Vehicle.Charge.SoC != 68 || body.Vehicle.Charge.ChargeLimitSoC != 80 {
		t.Errorf("unexpected charge block: %+v", body.Vehicle.Charge)
	}
}
