package main

import (
	"sync"
)

// Hub 把新到的日志广播给所有「实时」订阅者。
// 订阅端消费不过来时直接丢（实时视图只需要看最新的，不需要补课）。
type Hub struct {
	mu   sync.RWMutex
	next int
	subs map[int]*subscriber
}

type subscriber struct {
	ch      chan Entry
	match   func(Entry) bool
	dropped int64
}

func NewHub() *Hub {
	return &Hub{subs: map[int]*subscriber{}}
}

func (h *Hub) Subscribe(match func(Entry) bool) (int, <-chan Entry) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	id := h.next
	sub := &subscriber{ch: make(chan Entry, 512), match: match}
	h.subs[id] = sub
	return id, sub.ch
}

func (h *Hub) Unsubscribe(id int) {
	h.mu.Lock()
	if sub, ok := h.subs[id]; ok {
		delete(h.subs, id)
		close(sub.ch)
	}
	h.mu.Unlock()
}

func (h *Hub) Publish(e Entry) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, sub := range h.subs {
		if sub.match != nil && !sub.match(e) {
			continue
		}
		select {
		case sub.ch <- e:
		default:
			sub.dropped++
		}
	}
}

func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}
