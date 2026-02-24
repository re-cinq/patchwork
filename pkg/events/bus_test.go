package events

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/re-cinq/patchwork/pkg/types"
)

func TestSubscribeAndPublish(t *testing.T) {
	bus := NewBus()

	var received atomic.Int32
	bus.Subscribe(nil, func(e types.Event) {
		received.Add(1)
	})

	bus.Publish(types.Event{Type: types.EventOpAppended, Timestamp: time.Now()})
	bus.Publish(types.Event{Type: types.EventChangeLanded, Timestamp: time.Now()})

	if got := received.Load(); got != 2 {
		t.Fatalf("received: got %d, want 2", got)
	}
}

func TestFilteredSubscription(t *testing.T) {
	bus := NewBus()

	var received atomic.Int32
	bus.Subscribe([]types.EventType{types.EventChangeLanded}, func(e types.Event) {
		received.Add(1)
	})

	bus.Publish(types.Event{Type: types.EventOpAppended, Timestamp: time.Now()})
	bus.Publish(types.Event{Type: types.EventChangeLanded, Timestamp: time.Now()})
	bus.Publish(types.Event{Type: types.EventTestResult, Timestamp: time.Now()})

	if got := received.Load(); got != 1 {
		t.Fatalf("received: got %d, want 1", got)
	}
}

func TestUnsubscribe(t *testing.T) {
	bus := NewBus()

	var received atomic.Int32
	id := bus.Subscribe(nil, func(e types.Event) {
		received.Add(1)
	})

	bus.Publish(types.Event{Type: types.EventOpAppended, Timestamp: time.Now()})
	bus.Unsubscribe(id)
	bus.Publish(types.Event{Type: types.EventOpAppended, Timestamp: time.Now()})

	if got := received.Load(); got != 1 {
		t.Fatalf("received: got %d, want 1", got)
	}
}

func TestChannel(t *testing.T) {
	bus := NewBus()

	ch, cancel := bus.Channel(nil, 10)
	defer cancel()

	bus.Publish(types.Event{Type: types.EventOpAppended, Timestamp: time.Now()})

	select {
	case e := <-ch:
		if e.Type != types.EventOpAppended {
			t.Fatalf("type: got %q, want %q", e.Type, types.EventOpAppended)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for event")
	}
}

func TestPublishAsync(t *testing.T) {
	bus := NewBus()

	var received atomic.Int32
	bus.Subscribe(nil, func(e types.Event) {
		received.Add(1)
	})

	bus.PublishAsync(types.Event{Type: types.EventOpAppended, Timestamp: time.Now()})

	// Wait for async delivery.
	time.Sleep(50 * time.Millisecond)

	if got := received.Load(); got != 1 {
		t.Fatalf("received: got %d, want 1", got)
	}
}

func TestEventHelpers(t *testing.T) {
	op := &types.Operation{
		ID:       42,
		ChangeID: "ch-1",
		Path:     "src/main.go",
		OpType:   types.OpFileCreate,
		AgentID:  "agent-1",
	}

	e := OpAppendedEvent(op)
	if e.Type != types.EventOpAppended {
		t.Fatalf("type: got %q", e.Type)
	}
	if e.Data["seq"] != uint64(42) {
		t.Fatalf("seq: got %v", e.Data["seq"])
	}

	e2 := ChangeLandedEvent("ch-1", 3)
	if e2.Type != types.EventChangeLanded {
		t.Fatalf("type: got %q", e2.Type)
	}
	if e2.Data["change_id"] != "ch-1" {
		t.Fatalf("change_id: got %v", e2.Data["change_id"])
	}
}
