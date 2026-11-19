package qq

import (
	"myai/internal/store"
	"strings"
	"testing"
)

func TestSessionCloseSpeaksUpWithPendingOutbox(t *testing.T) {
	setupQQStore(t)
	wake := withWakeSpy(t)
	if err := store.AddOutbox("欠着的一句老话", nil); err != nil {
		t.Fatalf("store.AddOutbox: %v", err)
	}

	out := captureStderrText(t, speakUpOnSessionClose)

	if *wake != 1 {
		t.Fatalf("会话收尾有欠话应触发一次 wake,得到 %d 次", *wake)
	}
	if !strings.Contains(out, "[收尾] 有想说的话,趁告别说出口") {
		t.Fatalf("应记收尾开口日志: %q", out)
	}
}

func TestSessionCloseStaysQuietWithoutPendingOutbox(t *testing.T) {
	setupQQStore(t)
	wake := withWakeSpy(t)

	out := captureStderrText(t, speakUpOnSessionClose)

	if *wake != 0 {
		t.Fatalf("会话收尾无欠话不应触发 wake,得到 %d 次", *wake)
	}
	if strings.Contains(out, "[收尾]") {
		t.Fatalf("无欠话不应有收尾日志: %q", out)
	}
}
