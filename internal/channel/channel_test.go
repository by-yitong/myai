package channel

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

var (
	errTestModel = errors.New("model fail")
	errTestPush  = errors.New("push fail")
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

func (f *fakeChannel) Name() string { return f.chName }

func (f *fakeChannel) Start() error {
	f.mu.Lock()
	f.starts++
	f.mu.Unlock()
	return f.startErr
}

func (f *fakeChannel) CanPushMaster() bool { return f.pushable }

func (f *fakeChannel) PushMaster(text string) error {
	f.mu.Lock()
	f.pushed = append(f.pushed, text)
	f.mu.Unlock()
	return f.pushErr
}

func swapHub(t *testing.T) *Hub {
	t.Helper()
	orig := Default
	h := &Hub{}
	Default = h
	t.Cleanup(func() { Default = orig })
	return h
}

func TestPushMasterFirstSuccessWins(t *testing.T) {
	h := swapHub(t)
	failing := &fakeChannel{chName: "a", pushable: true, pushErr: errTestPush}
	working := &fakeChannel{chName: "b", pushable: true}
	h.register(failing)
	h.register(working)

	if err := PushMaster("在吗"); err != nil {
		t.Fatalf("有渠道推送成功时 PushMaster 应返回 nil: %v", err)
	}
	if len(failing.pushed) != 1 {
		t.Fatalf("应先尝试注册顺序里的第一个可推渠道: %+v", failing.pushed)
	}
	if len(working.pushed) != 1 || working.pushed[0] != "在吗" {
		t.Fatalf("第一个渠道失败后应由第二个渠道送出: %+v", working.pushed)
	}
}

func TestPushMasterNoPushableReturnsError(t *testing.T) {
	h := swapHub(t)

	if err := PushMaster("x"); err == nil {
		t.Fatalf("空 Default 推送应返回错误")
	}

	h.register(&fakeChannel{chName: "a", pushable: false})
	if err := PushMaster("x"); err == nil {
		t.Fatalf("无可推渠道时推送应返回错误")
	}
	if CanPushMaster() {
		t.Fatalf("无可推渠道时 CanPushMaster 应为 false")
	}
}

func TestPushMasterAllFailReturnsError(t *testing.T) {
	h := swapHub(t)
	h.register(&fakeChannel{chName: "a", pushable: true, pushErr: errTestPush})
	h.register(&fakeChannel{chName: "b", pushable: true, pushErr: errTestPush})

	err := PushMaster("x")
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
			if err := PushMaster("hi"); err != nil {
				t.Errorf("并发推送不应失败: %v", err)
			}
		}()
	}
	wg.Wait()

	if len(working.pushed) != 32 {
		t.Fatalf("32 次并发推送应全部由常驻可推渠道完成,实际 %d 次", len(working.pushed))
	}
}
