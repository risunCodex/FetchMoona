package engine

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrSubscriberCapReached is returned when a subscription cannot be created
// because the per-task or global subscriber cap is reached.
var ErrSubscriberCapReached = errors.New("engine: subscriber cap reached")

// TaskSubscription delivers the latest immutable state of a task over a
// capacity-one channel. It never blocks the tracker: stale snapshots are
// dropped, and the terminal snapshot is followed by a closed Done channel.
type TaskSubscription struct {
	id      string
	taskID  string
	updates chan Task
	done    chan struct{}
	once    sync.Once
}

// Task returns the latest task snapshot, or (zero,false) if the subscription
// is terminated with no buffered snapshot.
func (s *TaskSubscription) Task() (Task, bool) {
	select {
	case t := <-s.updates:
		return t, true
	case <-s.done:
		select {
		case t := <-s.updates:
			return t, true
		default:
			return Task{}, false
		}
	default:
		select {
		case t := <-s.updates:
			return t, true
		case <-s.done:
			return Task{}, false
		}
	}
}

// Done is closed when the subscription terminates (terminal delivered or task
// evicted). Callers may wait on it to observe completion without polling.
func (s *TaskSubscription) Done() <-chan struct{} { return s.done }

// Updates returns the capacity-one latest-state channel.
func (s *TaskSubscription) Updates() <-chan Task { return s.updates }

// Update delivers a snapshot without blocking. If the buffer is full the old
// value is dropped (latest-wins).
func (s *TaskSubscription) Update(t Task) {
	select {
	case s.updates <- t:
	default:
	}
}

// Close terminates the subscription and is safe to call more than once.
func (s *TaskSubscription) Close() {
	s.once.Do(func() { close(s.done) })
}

const (
	defaultGlobalSubscriberCap = 256
	perTaskSubscriberCap       = 32
)

type subscribeEntry struct {
	taskID string
	subs   map[string]*TaskSubscription
}

// TaskSubscriberHub manages bounded, terminal-aware task subscriptions.
type TaskSubscriberHub struct {
	mu       sync.Mutex
	entries  map[string]*subscribeEntry
	subs     map[*TaskSubscription]struct{}
	capTotal int
	capPer   int
	next     int64
}

// NewSubscriberHub creates a hub with bounded per-task and global caps.
func NewSubscriberHub() *TaskSubscriberHub {
	return &TaskSubscriberHub{
		entries:  make(map[string]*subscribeEntry),
		subs:     make(map[*TaskSubscription]struct{}),
		capTotal: defaultGlobalSubscriberCap,
		capPer:   perTaskSubscriberCap,
	}
}

// Subscribe registers a new subscription for taskID and returns it, seeding it
// with the current snapshot (when non-empty). If the global or per-task cap is
// reached the new subscriber is denied with ErrSubscriberCapReached. A task
// that is already terminal yields a pre-closed subscription carrying the
// terminal snapshot.
func (h *TaskSubscriberHub) Subscribe(taskID string, current Task) (*TaskSubscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.subs) >= h.capTotal {
		return nil, ErrSubscriberCapReached
	}
	entry := h.entries[taskID]
	if entry == nil {
		entry = &subscribeEntry{taskID: taskID, subs: make(map[string]*TaskSubscription)}
		h.entries[taskID] = entry
	} else if len(entry.subs) >= h.capPer {
		return nil, ErrSubscriberCapReached
	}

	h.next++
	id := fmt.Sprintf("%s-%d", taskID, h.next)
	sub := &TaskSubscription{
		id:      id,
		taskID:  taskID,
		updates: make(chan Task, 1),
		done:    make(chan struct{}),
	}
	if current.ID != "" {
		sub.Update(current)
	}
	if current.Status.IsTerminal() {
		sub.Close()
	}
	entry.subs[id] = sub
	h.subs[sub] = struct{}{}
	return sub, nil
}

// Publish broadcasts a snapshot to all subscribers of taskID. On a terminal
// state it delivers the final snapshot, closes every subscriber, and removes
// the task entry so future subscriptions see an immutably terminal state.
func (h *TaskSubscriberHub) Publish(taskID string, t Task) {
	h.mu.Lock()
	entry := h.entries[taskID]
	if entry == nil {
		h.mu.Unlock()
		return
	}
	for _, sub := range entry.subs {
		sub.Update(t)
		if t.Status.IsTerminal() {
			sub.Close()
		}
	}
	if t.Status.IsTerminal() {
		delete(h.entries, taskID)
	}
	h.mu.Unlock()
}

// Unsubscribe closes and removes every subscription for taskID.
func (h *TaskSubscriberHub) Unsubscribe(taskID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := h.entries[taskID]
	if entry == nil {
		return
	}
	for _, sub := range entry.subs {
		sub.Close()
		delete(h.subs, sub)
	}
	delete(h.entries, taskID)
}

// CloseAll terminates and removes every active subscription.
func (h *TaskSubscriberHub) CloseAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		sub.Close()
	}
	clear(h.entries)
	clear(h.subs)
}

// EvictExpired is advisory and always returns 0: terminal tasks are pruned in
// Publish, and the ProgressTracker owns eviction via Unsubscribe.
func (h *TaskSubscriberHub) EvictExpired(time.Time) int { return 0 }
