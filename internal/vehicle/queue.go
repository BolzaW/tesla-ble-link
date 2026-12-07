package vehicle

import (
	"errors"
	"sync"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/ble"
)

// ErrQueueFull is returned when the pending command queue reaches its capacity.
var ErrQueueFull = errors.New("command queue is full")

// QueuedCommand wraps a ble.Command with one or more completion channels
// so deduplicated callers all receive the final execution result.
type QueuedCommand struct {
	Cmd     ble.Command
	waiters []chan error
}

// Resolve notifies all callers waiting on this command.
func (q *QueuedCommand) Resolve(err error) {
	for _, ch := range q.waiters {
		ch <- err
		close(ch)
	}
}

// CommandQueue is a serialized, deduplicating FIFO queue for BLE commands.
type CommandQueue struct {
	mu      sync.Mutex
	items   []*QueuedCommand
	maxSize int
	notify  chan struct{}
}

// NewCommandQueue creates a CommandQueue with the given max pending size.
func NewCommandQueue(maxSize int) *CommandQueue {
	if maxSize <= 0 {
		maxSize = 32
	}
	return &CommandQueue{
		maxSize: maxSize,
		notify:  make(chan struct{}, 1),
	}
}

// Notify returns a channel signaled whenever a command is enqueued.
func (q *CommandQueue) Notify() <-chan struct{} {
	return q.notify
}

// Enqueue adds cmd to the queue and returns a channel that receives its execution result.
//
// Deduplication rules:
//   - If an identical command (same Action & Value) is already pending, it is coalesced.
//   - For setpoint actions (ActionSetAmps, ActionSetLimit), a newer value replaces the
//     pending command's value so rapid EVCC/HA adjustments only transmit the latest setpoint.
func (q *CommandQueue) Enqueue(cmd ble.Command) (<-chan error, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	waiter := make(chan error, 1)

	for _, existing := range q.items {
		if existing.Cmd.Action != cmd.Action {
			continue
		}
		if existing.Cmd.Value == cmd.Value {
			existing.waiters = append(existing.waiters, waiter)
			return waiter, nil
		}
		if isReplaceableSetpoint(cmd.Action) {
			existing.Cmd.Value = cmd.Value
			existing.waiters = append(existing.waiters, waiter)
			return waiter, nil
		}
	}

	if len(q.items) >= q.maxSize {
		return nil, ErrQueueFull
	}

	q.items = append(q.items, &QueuedCommand{
		Cmd:     cmd,
		waiters: []chan error{waiter},
	})
	q.signalLocked()
	return waiter, nil
}

// Pop removes and returns the next pending command, or nil if empty.
func (q *CommandQueue) Pop() *QueuedCommand {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	item := q.items[0]
	q.items = q.items[1:]
	return item
}

// Len returns the number of currently queued commands.
func (q *CommandQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// DrainWithError resolves and removes all pending commands with err (used on shutdown).
func (q *CommandQueue) DrainWithError(err error) {
	q.mu.Lock()
	items := q.items
	q.items = nil
	q.mu.Unlock()

	for _, item := range items {
		item.Resolve(err)
	}
}

func (q *CommandQueue) signalLocked() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func isReplaceableSetpoint(action ble.Action) bool {
	return action == ble.ActionSetAmps || action == ble.ActionSetLimit
}

// Backoff implements exponential backoff (5s -> 15s -> 45s -> 120s) to prevent BLE lockout.
type Backoff struct {
	mu       sync.Mutex
	schedule []time.Duration
	failures int
	until    time.Time
	now      func() time.Time
}

// NewBackoff creates a Backoff with the default anti-lockout schedule.
func NewBackoff(schedule ...time.Duration) *Backoff {
	if len(schedule) == 0 {
		schedule = []time.Duration{
			5 * time.Second,
			15 * time.Second,
			45 * time.Second,
			120 * time.Second,
		}
	}
	return &Backoff{
		schedule: schedule,
		now:      time.Now,
	}
}

// RecordFailure advances the backoff step and returns the delay applied.
func (b *Backoff) RecordFailure() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	idx := b.failures
	if idx >= len(b.schedule) {
		idx = len(b.schedule) - 1
	}
	delay := b.schedule[idx]
	b.failures++
	b.until = b.now().Add(delay)
	return delay
}

// Reset clears consecutive failure state after any successful BLE exchange.
func (b *Backoff) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
	b.until = time.Time{}
}

// Remaining returns how long callers should wait before the next BLE attempt (0 if ready).
func (b *Backoff) Remaining() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.until.IsZero() {
		return 0
	}
	rem := b.until.Sub(b.now())
	if rem < 0 {
		return 0
	}
	return rem
}

// Failures returns the current consecutive failure count.
func (b *Backoff) Failures() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failures
}
