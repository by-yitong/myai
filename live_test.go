package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

var errTestStart = errors.New("start fail")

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
	liveStartChannels = func(channels []aiChannel) {
		for _, ch := range channels {
			*started = append(*started, ch.name())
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
		startChannels([]aiChannel{
			&fakeChannel{chName: "ok"},
			&fakeChannel{chName: "bad", startErr: errTestStart},
		})
	})
	if !strings.Contains(out, "bad") || !strings.Contains(out, "启动失败") {
		t.Fatalf("启动失败的渠道应记 stderr: %q", out)
	}
}

func TestRunLiveWithoutChannelStaysResident(t *testing.T) {
	swapHub(t)
	t.Setenv("QQ_APPID", "")
	t.Setenv("QQ_SECRET", "")
	started := injectLive(t)

	runLive()

	if len(*started) != 0 {
		t.Fatalf("无渠道时不应启动任何渠道: %+v", *started)
	}
}

func TestRunLiveMountsQQChannelWhenConfigured(t *testing.T) {
	swapHub(t)
	t.Setenv("QQ_APPID", "app")
	t.Setenv("QQ_SECRET", "sec")
	t.Setenv("QQ_MASTER_OPENID", "master-openid")
	started := injectLive(t)

	runLive()

	if len(*started) != 1 || (*started)[0] != "qq" {
		t.Fatalf("凭据齐全时 live 应挂载并启动 QQ 渠道: %+v", *started)
	}
}
