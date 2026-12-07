package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/vehicle"
)

// StatusProvider supplies cached vehicle state without touching BLE.
type StatusProvider interface {
	Snapshot() vehicle.Snapshot
}

// HealthProvider supplies MQTT connection state.
type HealthProvider interface {
	IsConnected() bool
}

// Config configures the lightweight read-only HTTP server.
type Config struct {
	Listen  string
	VIN     string
	Adapter string
	Version string
}

// Server exposes /health and /status over HTTP using only stdlib net/http.
type Server struct {
	cfg       Config
	status    StatusProvider
	mqtt      HealthProvider
	logger    *slog.Logger
	startedAt time.Time
	httpSrv   *http.Server
	mux       *http.ServeMux
}

// NewServer constructs an HTTP API server.
func NewServer(cfg Config, status StatusProvider, mqtt HealthProvider, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg:       cfg,
		status:    status,
		mqtt:      mqtt,
		logger:    logger.With("component", "http"),
		startedAt: time.Now().UTC(),
		mux:       http.NewServeMux(),
	}
	s.mux.HandleFunc("/health", s.handleHealth)
	s.mux.HandleFunc("/status", s.handleStatus)

	s.httpSrv = &http.Server{
		Addr:              cfg.Listen,
		Handler:           s.mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return s
}

// Handler returns the underlying http.Handler (useful for httptest).
func (s *Server) Handler() http.Handler {
	return s.mux
}

// Start begins listening and serving until ctx is canceled.
func (s *Server) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	s.logger.Info("HTTP API listening", "addr", ln.Addr().String())

	errCh := make(chan error, 1)
	go func() {
		if err := s.httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.httpSrv.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		return err
	}
}

type healthResponse struct {
	Status          string        `json:"status"`
	Version         string        `json:"version"`
	UptimeSec       int64         `json:"uptime_sec"`
	MQTTConnected   bool          `json:"mqtt_connected"`
	BLEAdapter      string        `json:"ble_adapter"`
	VehicleState    vehicle.State `json:"vehicle_state"`
	VehiclePresence bool          `json:"vehicle_presence"`
	LastError       string        `json:"last_error,omitempty"`
}

type statusResponse struct {
	VIN           string           `json:"vin"`
	Adapter       string           `json:"adapter"`
	Version       string           `json:"version"`
	MQTTConnected bool             `json:"mqtt_connected"`
	Vehicle       vehicle.Snapshot `json:"vehicle"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	mqttOK := s.mqtt != nil && s.mqtt.IsConnected()
	var snap vehicle.Snapshot
	if s.status != nil {
		snap = s.status.Snapshot()
	}

	resp := healthResponse{
		Status:          "ok",
		Version:         s.cfg.Version,
		UptimeSec:       int64(time.Since(s.startedAt).Seconds()),
		MQTTConnected:   mqttOK,
		BLEAdapter:      s.cfg.Adapter,
		VehicleState:    snap.State,
		VehiclePresence: snap.Presence,
		LastError:       snap.LastError,
	}

	code := http.StatusOK
	if !mqttOK {
		resp.Status = "degraded"
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, resp)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var snap vehicle.Snapshot
	if s.status != nil {
		snap = s.status.Snapshot()
	}
	resp := statusResponse{
		VIN:           s.cfg.VIN,
		Adapter:       s.cfg.Adapter,
		Version:       s.cfg.Version,
		MQTTConnected: s.mqtt != nil && s.mqtt.IsConnected(),
		Vehicle:       snap,
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
