package vehicle

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/ble"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type mockBLEClient struct {
	mu          sync.Mutex
	vcsecState  *ble.VCSECState
	vcsecErr    error
	chargeState *ble.ChargeState
	chargeErr   error
	cmdErr      error

	vcsecCalls  int
	chargeCalls int
	commands    []ble.Command
	onCommand   func(cmd ble.Command)
}

func (m *mockBLEClient) PollVCSEC(_ context.Context) (*ble.VCSECState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vcsecCalls++
	if m.vcsecErr != nil {
		return nil, m.vcsecErr
	}
	cp := *m.vcsecState
	return &cp, nil
}

func (m *mockBLEClient) PollCharge(_ context.Context) (*ble.ChargeState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chargeCalls++
	if m.chargeErr != nil {
		return nil, m.chargeErr
	}
	cp := *m.chargeState
	return &cp, nil
}

func (m *mockBLEClient) ExecuteCommand(_ context.Context, cmd ble.Command) error {
	m.mu.Lock()
	m.commands = append(m.commands, cmd)
	cb := m.onCommand
	err := m.cmdErr
	m.mu.Unlock()
	if cb != nil {
		cb(cmd)
	}
	return err
}

func (m *mockBLEClient) Close() error { return nil }

func (m *mockBLEClient) stats() (vcsec, charge int, cmds []ble.Command) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ble.Command, len(m.commands))
	copy(out, m.commands)
	return m.vcsecCalls, m.chargeCalls, out
}

func TestStateMachineTransitions(t *testing.T) {
	sm := NewStateMachine(discardLogger())
	if sm.State() != StateUnknown || sm.ShouldPollInfotainment() {
		t.Fatalf("expected Unknown and ShouldPollInfotainment=false, got %s", sm.State())
	}

	// Unknown -> Awake
	sm.ApplyVCSEC(&ble.VCSECState{SleepStatus: ble.SleepStatusAwake, Locked: true, RSSI: -55})
	if sm.State() != StateAwake || !sm.ShouldPollInfotainment() {
		t.Fatalf("expected Awake, got %s", sm.State())
	}

	// Awake -> Charging
	sm.ApplyCharge(&ble.ChargeState{SoC: 62, ChargingState: "Charging", IsCharging: true, ChargeAmps: 16})
	if sm.State() != StateCharging || !sm.ShouldPollInfotainment() {
		t.Fatalf("expected Charging, got %s", sm.State())
	}

	// VCSEC awake while charging keeps Charging state
	sm.ApplyVCSEC(&ble.VCSECState{SleepStatus: ble.SleepStatusAwake, Locked: true, RSSI: -54})
	if sm.State() != StateCharging {
		t.Fatalf("expected to remain Charging, got %s", sm.State())
	}

	// Charging -> Awake when charge stops
	sm.ApplyCharge(&ble.ChargeState{SoC: 80, ChargingState: "Complete", IsCharging: false})
	if sm.State() != StateAwake {
		t.Fatalf("expected Awake after charge complete, got %s", sm.State())
	}

	// Awake -> Asleep
	sm.ApplyVCSEC(&ble.VCSECState{SleepStatus: ble.SleepStatusAsleep, Locked: true, RSSI: -56})
	if sm.State() != StateAsleep || sm.ShouldPollInfotainment() {
		t.Fatalf("expected Asleep with ShouldPollInfotainment=false, got %s", sm.State())
	}

	// Asleep -> Away
	sm.ApplyAway(ble.ErrVehicleAway)
	if sm.State() != StateAway || sm.ShouldPollInfotainment() {
		t.Fatalf("expected Away, got %s", sm.State())
	}
	if snap := sm.Snapshot(); snap.Presence {
		t.Fatalf("expected Presence=false when Away")
	}
}

func TestUnlockedInGarageStaysAsleep(t *testing.T) {
	sm := NewStateMachine(discardLogger())

	// Car is parked UNLOCKED in the garage, but VCSEC reports ASLEEP.
	snap := sm.ApplyVCSEC(&ble.VCSECState{
		SleepStatus: ble.SleepStatusAsleep,
		Locked:      false,
		RSSI:        -48,
	})

	if snap.State != StateAsleep {
		t.Fatalf("unlocked car in garage must stay StateAsleep, got %s", snap.State)
	}
	if !snap.Asleep || snap.Locked {
		t.Fatalf("expected Asleep=true and Locked=false, got asleep=%v locked=%v", snap.Asleep, snap.Locked)
	}
	if sm.ShouldPollInfotainment() {
		t.Fatal("NO_WAKE_SKIP violated: unlocked sleeping car must NOT trigger Infotainment polling")
	}
}

func TestCommandQueueDeduplication(t *testing.T) {
	q := NewCommandQueue(8)

	ch1, err := q.Enqueue(ble.Command{Action: ble.ActionSetAmps, Value: 10})
	if err != nil {
		t.Fatalf("enqueue 1: %v", err)
	}
	// Exact duplicate -> coalesced
	ch2, err := q.Enqueue(ble.Command{Action: ble.ActionSetAmps, Value: 10})
	if err != nil {
		t.Fatalf("enqueue 2: %v", err)
	}
	// Newer setpoint for same action -> replaces value in-place
	ch3, err := q.Enqueue(ble.Command{Action: ble.ActionSetAmps, Value: 14})
	if err != nil {
		t.Fatalf("enqueue 3: %v", err)
	}
	// Distinct action -> appended
	ch4, err := q.Enqueue(ble.Command{Action: ble.ActionLock})
	if err != nil {
		t.Fatalf("enqueue 4: %v", err)
	}

	if q.Len() != 2 {
		t.Fatalf("expected queue length 2 after deduplication, got %d", q.Len())
	}

	first := q.Pop()
	if first.Cmd.Action != ble.ActionSetAmps || first.Cmd.Value != 14 {
		t.Fatalf("expected latest setpoint set_amps(14), got %+v", first.Cmd)
	}
	first.Resolve(nil)

	for i, ch := range []<-chan error{ch1, ch2, ch3} {
		if err := <-ch; err != nil {
			t.Errorf("waiter %d expected nil, got %v", i+1, err)
		}
	}

	second := q.Pop()
	if second.Cmd.Action != ble.ActionLock {
		t.Fatalf("expected second command lock, got %+v", second.Cmd)
	}
	second.Resolve(nil)
	if err := <-ch4; err != nil {
		t.Errorf("waiter 4 expected nil, got %v", err)
	}
}

func TestBackoffScheduleAndReset(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	b := NewBackoff(5*time.Second, 15*time.Second, 45*time.Second, 120*time.Second)
	b.now = func() time.Time { return now }

	want := []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second, 120 * time.Second, 120 * time.Second}
	for i, w := range want {
		got := b.RecordFailure()
		if got != w {
			t.Fatalf("step %d: expected %v, got %v", i, w, got)
		}
		if rem := b.Remaining(); rem != w {
			t.Fatalf("step %d: expected remaining %v, got %v", i, w, rem)
		}
	}

	b.Reset()
	if b.Failures() != 0 || b.Remaining() != 0 {
		t.Fatalf("expected reset backoff, got failures=%d rem=%v", b.Failures(), b.Remaining())
	}
}

func TestControllerNoWakeSkipWhenAsleep(t *testing.T) {
	mock := &mockBLEClient{
		vcsecState: &ble.VCSECState{
			SleepStatus: ble.SleepStatusAsleep,
			Locked:      false, // unlocked in garage
			RSSI:        -50,
		},
		chargeState: &ble.ChargeState{SoC: 75},
	}

	ctrl := NewController(mock, PollerConfig{
		VCSECInterval:        25 * time.Millisecond,
		InfotainmentInterval: 20 * time.Millisecond,
		ChargingInterval:     15 * time.Millisecond,
		AwayInterval:         50 * time.Millisecond,
		CommandTimeout:       time.Second,
		WakeOnCommand:        false,
	}, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ctrl.Run(ctx) }()

	// Wait for at least 2 VCSEC polls.
	time.Sleep(70 * time.Millisecond)

	// Infotainment command must be fast-rejected without touching BLE.
	resCh, err := ctrl.EnqueueCommand(ble.Command{Action: ble.ActionSetAmps, Value: 10})
	if err != nil {
		t.Fatalf("EnqueueCommand(set_amps): %v", err)
	}
	if err := <-resCh; !errors.Is(err, ble.ErrVehicleAsleep) {
		t.Fatalf("expected ErrVehicleAsleep, got %v", err)
	}

	// VCSEC command (lock) MUST still work while asleep.
	lockCh, err := ctrl.EnqueueCommand(ble.Command{Action: ble.ActionLock})
	if err != nil {
		t.Fatalf("EnqueueCommand(lock): %v", err)
	}
	if err := <-lockCh; err != nil {
		t.Fatalf("expected lock to succeed while asleep, got %v", err)
	}

	cancel()
	<-done

	vcsecCalls, chargeCalls, cmds := mock.stats()
	if vcsecCalls < 2 {
		t.Errorf("expected >= 2 VCSEC polls, got %d", vcsecCalls)
	}
	if chargeCalls != 0 {
		t.Errorf("NO_WAKE_SKIP violated: expected 0 Infotainment PollCharge calls while asleep, got %d", chargeCalls)
	}
	if len(cmds) != 1 || cmds[0].Action != ble.ActionLock {
		t.Errorf("expected only [lock] executed, got %+v", cmds)
	}
}

func TestControllerWakeOnCommandEnabled(t *testing.T) {
	mock := &mockBLEClient{
		vcsecState: &ble.VCSECState{
			SleepStatus: ble.SleepStatusAsleep,
			Locked:      true,
			RSSI:        -52,
		},
		chargeState: &ble.ChargeState{SoC: 60, ChargingState: "Charging", IsCharging: true, ChargeAmps: 10},
	}
	mock.onCommand = func(cmd ble.Command) {
		if cmd.Action == ble.ActionWake {
			mock.mu.Lock()
			mock.vcsecState.SleepStatus = ble.SleepStatusAwake
			mock.mu.Unlock()
		}
	}

	ctrl := NewController(mock, PollerConfig{
		VCSECInterval:        200 * time.Millisecond,
		InfotainmentInterval: 200 * time.Millisecond,
		ChargingInterval:     200 * time.Millisecond,
		AwayInterval:         200 * time.Millisecond,
		CommandTimeout:       time.Second,
		WakeOnCommand:        true,
	}, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ctrl.Run(ctx) }()

	// Give initial VCSEC poll time to see Asleep.
	time.Sleep(30 * time.Millisecond)

	resCh, err := ctrl.EnqueueCommand(ble.Command{Action: ble.ActionSetAmps, Value: 10})
	if err != nil {
		t.Fatalf("EnqueueCommand: %v", err)
	}
	if err := <-resCh; err != nil {
		t.Fatalf("expected set_amps with wake_on_command=true to succeed, got %v", err)
	}

	cancel()
	<-done

	_, _, cmds := mock.stats()
	if len(cmds) != 2 || cmds[0].Action != ble.ActionWake || cmds[1].Action != ble.ActionSetAmps {
		t.Fatalf("expected [wake, set_amps], got %+v", cmds)
	}
}

func TestControllerDifferentialPollingCharging(t *testing.T) {
	mock := &mockBLEClient{
		vcsecState: &ble.VCSECState{
			SleepStatus: ble.SleepStatusAwake,
			Locked:      true,
			RSSI:        -45,
		},
		chargeState: &ble.ChargeState{
			SoC:           55,
			ChargingState: "Charging",
			IsCharging:    true,
			ChargeAmps:    16,
		},
	}

	ctrl := NewController(mock, PollerConfig{
		VCSECInterval:        200 * time.Millisecond,
		InfotainmentInterval: 200 * time.Millisecond,
		ChargingInterval:     25 * time.Millisecond,
		AwayInterval:         200 * time.Millisecond,
		CommandTimeout:       time.Second,
	}, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ctrl.Run(ctx) }()

	time.Sleep(90 * time.Millisecond)
	snap := ctrl.Snapshot()
	cancel()
	<-done

	if snap.State != StateCharging {
		t.Fatalf("expected StateCharging, got %s", snap.State)
	}
	_, chargeCalls, _ := mock.stats()
	if chargeCalls < 3 {
		t.Errorf("expected fast charging polls (>=3), got %d", chargeCalls)
	}
}

func TestControllerBackoffOnMaxConnections(t *testing.T) {
	mock := &mockBLEClient{
		vcsecErr: ble.ErrMaxConnectionsExceeded,
	}

	ctrl := NewController(mock, PollerConfig{
		VCSECInterval:        10 * time.Millisecond,
		InfotainmentInterval: 10 * time.Millisecond,
		ChargingInterval:     10 * time.Millisecond,
		AwayInterval:         10 * time.Millisecond,
		CommandTimeout:       time.Second,
	}, discardLogger())
	ctrl.backoff = NewBackoff(80*time.Millisecond, 160*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ctrl.Run(ctx) }()

	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	vcsecCalls, chargeCalls, _ := mock.stats()
	if vcsecCalls != 1 {
		t.Errorf("expected backoff to prevent flooding (1 VCSEC call in 50ms), got %d", vcsecCalls)
	}
	if chargeCalls != 0 {
		t.Errorf("expected 0 Infotainment calls, got %d", chargeCalls)
	}
	if snap := ctrl.Snapshot(); snap.LastError == "" {
		t.Error("expected LastError to be recorded on max connections error")
	}
}
