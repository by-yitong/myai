package live

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"myai/internal/channel"
)

var errTestStart = errors.New("start fail")

type fakeChannel struct {
	chName   string
	pushable bool
	pushErr  error
	startErr error
}

func (f *fakeChannel) Name() string            { return f.chName }
func (f *fakeChannel) Start() error            { return f.startErr }
func (f *fakeChannel) CanPushMaster() bool     { return f.pushable }
func (f *fakeChannel) PushMaster(string) error { return f.pushErr }

func captureStderrText(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	fn()
	w.Close()
	os.Stderr = orig
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	return string(b)
}

func injectLive(t *testing.T) *[]string {
	t.Helper()
	t.Setenv("QQ_HEARTBEAT_MINUTES", "0")
	t.Setenv("QQ_REFLECT_MINUTES", "0")
	origStart, origWait := liveStartChannels, liveWaitInterrupt
	started := &[]string{}
	liveStartChannels = func(channels []channel.AIChannel) {
		for _, ch := range channels {
			*started = append(*started, ch.Name())
		}
	}
	liveWaitInterrupt = func() {}
	t.Cleanup(func() {
		liveStartChannels, liveWaitInterrupt = origStart, origWait
	})
	return started
}

func TestStartChannelsEmptyStaysHeartbeatOnly(t *testing.T) {
	out := captureStderrText(t, func() { startChannels(nil) })
	if !strings.Contains(out, "无任何消息渠道") {
		t.Fatalf("无渠道启动时应明确提示仅心跳模式: %q", out)
	}
}

func TestStartChannelsStartsEachAndReportsFailure(t *testing.T) {
	out := captureStderrText(t, func() {
		startChannels([]channel.AIChannel{
			&fakeChannel{chName: "ok"},
			&fakeChannel{chName: "bad", startErr: errTestStart},
		})
	})
	if !strings.Contains(out, "bad") || !strings.Contains(out, "启动失败") {
		t.Fatalf("启动失败的渠道应记 stderr: %q", out)
	}
}

func TestRunLiveWithoutChannelStaysResident(t *testing.T) {
	started := injectLive(t)

	Run()

	if len(*started) != 0 {
		t.Fatalf("无渠道时不应启动任何渠道: %+v", *started)
	}
}
