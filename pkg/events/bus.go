// Package events provides an in-process pub/sub event bus.
package events

import (
	"sync"
	"time"

	"github.com/re-cinq/patchwork/pkg/types"
)

// Handler is a function that processes an event.
type Handler func(event types.Event)

// Subscription represents an active event subscription.
type Subscription struct {
	id      uint64
	types   []types.EventType // empty means all events
	handler Handler
}

// Bus is an in-process event bus for broadcasting system events.
type Bus struct {
	mu      sync.RWMutex
	subs    map[uint64]*Subscription
	nextID  uint64
}

// NewBus creates a new event bus.
func NewBus() *Bus {
	return &Bus{
		subs: make(map[uint64]*Subscription),
	}
}

// Subscribe registers a handler for specific event types. Pass nil/empty for all events.
// Returns a subscription ID for later unsubscription.
func (b *Bus) Subscribe(eventTypes []types.EventType, handler Handler) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.nextID++
	id := b.nextID
	b.subs[id] = &Subscription{
		id:      id,
		types:   eventTypes,
		handler: handler,
	}
	return id
}

// Unsubscribe removes a subscription by ID.
func (b *Bus) Unsubscribe(id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.subs, id)
}

// Publish sends an event to all matching subscribers.
func (b *Bus) Publish(event types.Event) {
	b.mu.RLock()
	// Copy subscribers to avoid holding lock during handler execution.
	var handlers []Handler
	for _, sub := range b.subs {
		if matchesTypes(sub.types, event.Type) {
			handlers = append(handlers, sub.handler)
		}
	}
	b.mu.RUnlock()

	for _, h := range handlers {
		h(event)
	}
}

// PublishAsync sends an event to all matching subscribers without blocking.
func (b *Bus) PublishAsync(event types.Event) {
	b.mu.RLock()
	var handlers []Handler
	for _, sub := range b.subs {
		if matchesTypes(sub.types, event.Type) {
			handlers = append(handlers, sub.handler)
		}
	}
	b.mu.RUnlock()

	for _, h := range handlers {
		go h(event)
	}
}

// Channel returns a channel that receives events matching the given types.
// Close the returned cancel function to unsubscribe and close the channel.
func (b *Bus) Channel(eventTypes []types.EventType, bufSize int) (<-chan types.Event, func()) {
	ch := make(chan types.Event, bufSize)
	id := b.Subscribe(eventTypes, func(e types.Event) {
		select {
		case ch <- e:
		default:
			// Drop if buffer full — subscriber is too slow.
		}
	})
	cancel := func() {
		b.Unsubscribe(id)
		close(ch)
	}
	return ch, cancel
}

func matchesTypes(filter []types.EventType, eventType types.EventType) bool {
	if len(filter) == 0 {
		return true
	}
	for _, t := range filter {
		if t == eventType {
			return true
		}
	}
	return false
}

// Helper functions for constructing common events.

func OpAppendedEvent(op *types.Operation) types.Event {
	return types.Event{
		Type:      types.EventOpAppended,
		Timestamp: time.Now().UTC(),
		Data: map[string]any{
			"seq":       op.ID,
			"change_id": op.ChangeID,
			"path":      op.Path,
			"op_type":   string(op.OpType),
			"agent_id":  op.AgentID,
		},
	}
}

func ChangeLandedEvent(changeID string, version uint32) types.Event {
	return types.Event{
		Type:      types.EventChangeLanded,
		Timestamp: time.Now().UTC(),
		Data: map[string]any{
			"change_id": changeID,
			"version":   version,
		},
	}
}

func ConflictDetectedEvent(conflict types.ConflictEvent) types.Event {
	return types.Event{
		Type:      types.EventConflictDetected,
		Timestamp: time.Now().UTC(),
		Data: map[string]any{
			"path":           conflict.Path,
			"your_change":    conflict.YourChange,
			"your_version":   conflict.YourVersion,
			"conflicting_op": conflict.ConflictingOp,
		},
	}
}

func TestResultEvent(changeID string, version uint32, result types.TestResult) types.Event {
	return types.Event{
		Type:      types.EventTestResult,
		Timestamp: time.Now().UTC(),
		Data: map[string]any{
			"change_id": changeID,
			"version":   version,
			"status":    string(result.Status),
			"output":    result.Output,
		},
	}
}
