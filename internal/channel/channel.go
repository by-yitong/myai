package channel

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

type AIChannel interface {
	Name() string
	Start() error
	CanPushMaster() bool
	PushMaster(text string) error
}

var errNoPushableChannel = errors.New("没有可主动推送主人的渠道")

type Hub struct {
	mu       sync.Mutex
	channels []AIChannel
}

var Default = &Hub{}

func ResetForTest() { Default = &Hub{} }

func Register(ch AIChannel) {
	Default.register(ch)
}

func (h *Hub) register(ch AIChannel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.channels = append(h.channels, ch)
}

func Find(name string) AIChannel {
	return Default.find(name)
}

func (h *Hub) find(name string) AIChannel {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ch := range h.channels {
		if ch.Name() == name {
			return ch
		}
	}
	return nil
}

func List() []AIChannel {
	return Default.list()
}

func (h *Hub) list() []AIChannel {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]AIChannel, len(h.channels))
	copy(out, h.channels)
	return out
}

func (h *Hub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.channels)
}

func CanPushMaster() bool {
	for _, ch := range Default.list() {
		if ch.CanPushMaster() {
			return true
		}
	}
	return false
}

func PushMaster(text string) error {
	var failures []string
	for _, ch := range Default.list() {
		if !ch.CanPushMaster() {
			continue
		}
		if err := ch.PushMaster(text); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", ch.Name(), err))
			continue
		}
		return nil
	}
	if len(failures) > 0 {
		return fmt.Errorf("所有可推送渠道均失败: %s", strings.Join(failures, "; "))
	}
	return errNoPushableChannel
}
