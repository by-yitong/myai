package main

import (
	"strings"
	"sync"
	"testing"
)

type fakeChannel struct {
	chName   string
	pushable bool
	pushErr  error
	startErr error
	mu       sync.Mutex
	pushed   []string
	starts   int
}

func (f *fakeChannel) name() string { return f.chName }

func (f *fakeChannel) start() error {
	f.mu.Lock()
	f.starts++
	f.mu.Unlock()
	return f.startErr
}

func (f *fakeChannel) canPushMaster() bool { return f.pushable }

func (f *fakeChannel) pushMaster(text string) error {
	f.mu.Lock()
	f.pushed = append(f.pushed, text)
	f.mu.Unlock()
	return f.pushErr
}

func swapHub(t *testing.T) *channelHub {
	t.Helper()
	orig := hub
	h := &channelHub{}
	hub = h
	t.Cleanup(func() { hub = orig })
	return h
}

func TestHubPushMasterFirstSuccessWins(t *testing.T) {
	h := swapHub(t)
	failing := &fakeChannel{chName: "a", pushable: true, pushErr: errTestPush}
	working := &fakeChannel{chName: "b", pushable: true}
	h.register(failing)
	h.register(working)

	if err := hubPushMaster("在吗"); err != nil {
		t.Fatalf("有渠道推送成功时 hubPushMaster 应返回 nil: %v", err)
	}
	if len(failing.pushed) != 1 {
		t.Fatalf("应先尝试注册顺序里的第一个可推渠道: %+v", failing.pushed)
	}
	if len(working.pushed) != 1 || working.pushed[0] != "在吗" {
		t.Fatalf("第一个渠道失败后应由第二个渠道送出: %+v", working.pushed)
	}
}

func TestHubPushMasterNoPushableReturnsError(t *testing.T) {
	h := swapHub(t)

	if err := hubPushMaster("x"); err == nil {
		t.Fatalf("空 hub 推送应返回错误")
	}

	h.register(&fakeChannel{chName: "a", pushable: false})
	if err := hubPushMaster("x"); err == nil {
		t.Fatalf("无可推渠道时推送应返回错误")
	}
	if hubCanPushMaster() {
		t.Fatalf("无可推渠道时 hubCanPushMaster 应为 false")
	}
}

func TestHubPushMasterAllFailReturnsError(t *testing.T) {
	h := swapHub(t)
	h.register(&fakeChannel{chName: "a", pushable: true, pushErr: errTestPush})
	h.register(&fakeChannel{chName: "b", pushable: true, pushErr: errTestPush})

	err := hubPushMaster("x")
	if err == nil {
		t.Fatalf("全部渠道失败时应返回错误")
	}
	if !strings.Contains(err.Error(), "a") || !strings.Contains(err.Error(), "b") {
		t.Fatalf("错误信息应包含每个失败渠道名: %v", err)
	}
}

func TestHubConcurrentRegisterAndPush(t *testing.T) {
	h := swapHub(t)
	working := &fakeChannel{chName: "seed", pushable: true}
	h.register(working)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			h.register(&fakeChannel{chName: "c", pushable: false})
		}()
		go func() {
			defer wg.Done()
			if err := hubPushMaster("hi"); err != nil {
				t.Errorf("并发推送不应失败: %v", err)
			}
		}()
	}
	wg.Wait()

	if len(working.pushed) != 32 {
		t.Fatalf("32 次并发推送应全部由常驻可推渠道完成,实际 %d 次", len(working.pushed))
	}
}

func TestMountQQChannelRequiresCredentials(t *testing.T) {
	swapHub(t)
	t.Setenv("QQ_APPID", "")
	t.Setenv("QQ_SECRET", "")

	if mountQQChannel() {
		t.Fatalf("凭据缺失时不应挂载 QQ 渠道")
	}
	if hub.find("qq") != nil {
		t.Fatalf("凭据缺失时 hub 里不应有 qq 渠道")
	}

	t.Setenv("QQ_APPID", "app")
	t.Setenv("QQ_SECRET", "sec")
	if !mountQQChannel() {
		t.Fatalf("凭据齐全时应挂载 QQ 渠道")
	}
	ch := hub.find("qq")
	if ch == nil {
		t.Fatalf("凭据齐全时 hub 里应有 qq 渠道")
	}
	if _, ok := ch.(*qqChannel); !ok {
		t.Fatalf("挂载的应是 qqChannel 实例: %T", ch)
	}

	mountQQChannel()
	if hub.count() != 1 {
		t.Fatalf("重复挂载应按渠道名去重,实际 %d 个渠道", hub.count())
	}
}
