package websearch

import (
	"strings"
	"testing"
)

func TestFormatWebHits(t *testing.T) {
	raw := []byte(`{"code":0,"data":{"results":[{"title":"标题A","url":"https://x","snippet":"摘要A"},{"title":"标题B","url":"https://y","content":"正文B"}]}}`)
	out, err := FormatWebHits(raw)
	if err != nil {
		t.Fatalf("formatWebHits: %v", err)
	}
	if !strings.Contains(out, "1. 标题A") || !strings.Contains(out, "https://x") || !strings.Contains(out, "摘要A") || !strings.Contains(out, "正文B") {
		t.Fatalf("结果应含标题/链接/摘要: %q", out)
	}
	empty := []byte(`{"code":0,"data":{"results":[]}}`)
	if out, err = FormatWebHits(empty); err != nil || !strings.Contains(out, "没有找到") {
		t.Fatalf("空结果提示: %q %v", out, err)
	}
	bad := []byte(`{"code":-1,"message":"rate limited"}`)
	if _, err = FormatWebHits(bad); err == nil {
		t.Fatal("非 0 code 应报错")
	}
}

func TestReadWebPageEmptyURL(t *testing.T) {
	if _, err := ReadWebPage("  "); err == nil {
		t.Fatal("空 URL 应报错")
	}
}
