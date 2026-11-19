package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

type aiChannel interface {
	name() string
	start() error
	canPushMaster() bool
	pushMaster(text string) error
}

var errNoPushableChannel = errors.New("没有可主动推送主人的渠道")

type channelHub struct {
	mu       sync.Mutex
	channels []aiChannel
}

var hub = &channelHub{}

func (h *channelHub) register(ch aiChannel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.channels = append(h.channels, ch)
}

func (h *channelHub) find(name string) aiChannel {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ch := range h.channels {
		if ch.name() == name {
			return ch
		}
	}
	return nil
}

func (h *channelHub) list() []aiChannel {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]aiChannel, len(h.channels))
	copy(out, h.channels)
	return out
}

func (h *channelHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.channels)
}

func hubCanPushMaster() bool {
	for _, ch := range hub.list() {
		if ch.canPushMaster() {
			return true
		}
	}
	return false
}

func hubPushMaster(text string) error {
	var failures []string
	for _, ch := range hub.list() {
		if !ch.canPushMaster() {
			continue
		}
		if err := ch.pushMaster(text); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", ch.name(), err))
			continue
		}
		return nil
	}
	if len(failures) > 0 {
		return fmt.Errorf("所有可推送渠道均失败: %s", strings.Join(failures, "; "))
	}
	return errNoPushableChannel
}

func mountQQChannel() bool {
	cfg := loadQQConfig()
	if !cfg.credReady() {
		return false
	}
	if hub.find(qqChannelName) != nil {
		return true
	}
	hub.register(&qqChannel{cfg: cfg})
	return true
}
