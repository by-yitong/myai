package image

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/by-yitong/botgo/dto"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"io"
	"myai/internal/llm"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupMemeDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatalf("造表情包文件失败: %v", err)
		}
	}
	t.Setenv("MEME_DIR", dir)
	ResetQueue()
	t.Cleanup(ResetQueue)
	return dir
}

func TestMemeSearchChineseAndCaseInsensitive(t *testing.T) {
	setupMemeDir(t, "狗00047-真让人头大.jpg", "奥特曼00001-安排.jpg", "CAT-01-happy.png", "dog00002-smile.gif")
	out := SearchMemes("头大")
	if !strings.Contains(out, "狗00047-真让人头大.jpg") {
		t.Fatalf("中文子串应命中: %s", out)
	}
	out = SearchMemes("cat")
	if !strings.Contains(out, "CAT-01-happy.png") || strings.Contains(out, "dog00002-smile.gif") {
		t.Fatalf("大小写不敏感应只命中 CAT: %s", out)
	}
	out = SearchMemes("dog")
	if !strings.Contains(out, "dog00002-smile.gif") || strings.Contains(out, "奥特曼00001-安排.jpg") {
		t.Fatalf("小写关键词应同样命中 dog 文件: %s", out)
	}
	if out := SearchMemes("不存在"); out != "[]" {
		t.Fatalf("未命中应返回空数组: %s", out)
	}
}

func TestMemeSearchLimitTenAndSorted(t *testing.T) {
	names := make([]string, 0, 15)
	for i := 0; i < 15; i++ {
		names = append(names, "猫"+string(rune('a'+i))+"-喵.jpg")
	}
	setupMemeDir(t, names...)
	out := SearchMemes("喵")
	var hits []memeNameOnly
	if err := json.Unmarshal([]byte(out), &hits); err != nil {
		t.Fatalf("返回非 JSON 数组: %s err=%v", out, err)
	}
	if len(hits) != 10 {
		t.Fatalf("应限 10 条,得到 %d", len(hits))
	}
	for i := 1; i < len(hits); i++ {
		if hits[i-1].Name > hits[i].Name {
			t.Fatalf("结果应按名称排序: %v", hits)
		}
	}
}

func TestMemeSearchMissingDir(t *testing.T) {
	t.Setenv("MEME_DIR", filepath.Join(t.TempDir(), "nope"))
	ResetQueue()
	t.Cleanup(ResetQueue)
	if out := SearchMemes("任意"); out != "[]" {
		t.Fatalf("目录不存在应返回空数组: %s", out)
	}
}

func TestSendMemeQueueAndValidation(t *testing.T) {
	setupMemeDir(t, "狗00047-真让人头大.jpg", "cat-02.jpg")
	out := QueueMemeForSend("狗00047-真让人头大.jpg")
	if !strings.Contains(out, `"ok"`) || !strings.Contains(out, "狗00047-真让人头大.jpg") {
		t.Fatalf("send_meme 入队应返回 ok: %s", out)
	}
	if len(DrainQueue()) != 1 {
		t.Fatalf("队列应有 1 张")
	}
	ResetQueue()

	for _, bad := range []string{"../secret.jpg", "/etc/passwd", "..", `a\..\b.jpg`, "sub/cat.jpg"} {
		if out := QueueMemeForSend(bad); !strings.Contains(out, `"error"`) || strings.Contains(out, "not found") {
			t.Fatalf("路径穿越 %q 应被拒绝: %s", bad, out)
		}
	}
	if out := QueueMemeForSend("没有这张.jpg"); out != `{"error":"meme not found"}` {
		t.Fatalf("不存在应返回 meme not found: %s", out)
	}

	if out := QueueMemeForSend("狗00047-真让人头大.jpg"); !strings.Contains(out, `"ok"`) {
		t.Fatalf("第 1 张应成功: %s", out)
	}
	if out := QueueMemeForSend("cat-02.jpg"); !strings.Contains(out, `"ok"`) {
		t.Fatalf("第 2 张应成功: %s", out)
	}
	if out := QueueMemeForSend("狗00047-真让人头大.jpg"); out != `{"error":"too many memes this turn"}` {
		t.Fatalf("第 3 张应超限: %s", out)
	}
	if len(DrainQueue()) != 2 {
		t.Fatalf("队列应只有 2 张")
	}
}

func TestDrawB64SuccessSavesAndEnqueues(t *testing.T) {
	setupMemeDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString([]byte("pngbytes")) + `"}]}`))
		_ = body
	}))
	defer srv.Close()
	t.Setenv("BASE_URL", srv.URL)
	t.Setenv("API_KEY", "sk-test")
	t.Setenv("DRAW_MODEL", "painter-1")

	out := DrawTool("一只猫在打字")
	if !strings.Contains(out, `"ok"`) || !strings.Contains(out, "generated_") {
		t.Fatalf("draw 应成功并返回文件: %s", out)
	}
	queued := DrainQueue()
	if len(queued) != 1 || !strings.HasSuffix(queued[0], ".png") {
		t.Fatalf("draw 应入队 1 张: %v", queued)
	}
	data, err := os.ReadFile(queued[0])
	if err != nil || string(data) != "pngbytes" {
		t.Fatalf("落盘文件内容不对: %q err=%v", data, err)
	}
}

func TestDrawURLBranchDownloads(t *testing.T) {
	setupMemeDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/img.png") {
			_, _ = w.Write([]byte("urlpng"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"` + srvURL(r) + `/img.png"}]}`))
	}))
	defer srv.Close()
	t.Setenv("BASE_URL", srv.URL)
	ResetQueue()
	t.Cleanup(ResetQueue)

	out := DrawTool("画个太阳")
	if !strings.Contains(out, `"ok"`) {
		t.Fatalf("url 分支应成功: %s", out)
	}
	queued := DrainQueue()
	if len(queued) != 1 {
		t.Fatalf("url 分支应入队 1 张: %v", queued)
	}
	data, _ := os.ReadFile(queued[0])
	if string(data) != "urlpng" {
		t.Fatalf("url 下载内容不对: %q", data)
	}
}

func srvURL(r *http.Request) string {
	return "http://" + r.Host
}

func TestDrawFailureReturnsError(t *testing.T) {
	setupMemeDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	t.Setenv("BASE_URL", srv.URL)
	ResetQueue()
	t.Cleanup(ResetQueue)

	if out := DrawTool("x"); out != `{"error":"draw failed"}` {
		t.Fatalf("404 应返回 draw failed: %s", out)
	}
	if len(DrainQueue()) != 0 {
		t.Fatalf("失败不应入队")
	}
}

func expectedStagingName(data []byte, contentType string) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])[:12] + stagingExt(contentType)
}

func stagingFileCount(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, memeStagingDirName))
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("读暂存目录失败: %v", err)
	}
	return len(entries)
}

func TestStagingExtInference(t *testing.T) {
	cases := map[string]string{
		"image/gif":                ".gif",
		"image/png":                ".png",
		"image/png; charset=utf-8": ".png",
		"image/jpeg":               ".jpg",
		"":                         ".jpg",
		"application/octet-stream": ".jpg",
	}
	for contentType, ext := range cases {
		if got := stagingExt(contentType); got != ext {
			t.Fatalf("stagingExt(%q) = %q, want %q", contentType, got, ext)
		}
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("net down")
}

func TestDescribeAttachmentStagesWithVisionModel(t *testing.T) {
	t.Setenv("VISION_MODEL", "vision-1")
	dir := setupMemeDir(t)
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("pngbytes"))
	}))
	defer imgSrv.Close()
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","created_at":1,"status":"completed","model":"vision-1","output":[{"type":"message","status":"completed","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"一只橘猫趴在键盘上\n"}]}]}`))
	}))
	defer llmSrv.Close()
	origClient := llm.Client
	llm.Client = openai.NewClient(option.WithAPIKey("sk-test"), option.WithBaseURL(llmSrv.URL))
	defer func() { llm.Client = origClient }()

	img := []byte("pngbytes")
	staging := expectedStagingName(img, "image/png")
	a := &dto.MessageAttachment{URL: imgSrv.URL + "/p.png", ContentType: "image/png"}
	want := "[图片:一只橘猫趴在键盘上" + stagingNoteText + staging + "]"
	if got := describeAttachment(a); got != want {
		t.Fatalf("识别成功应带暂存名: %q", got)
	}
	data, err := os.ReadFile(filepath.Join(dir, memeStagingDirName, staging))
	if err != nil || string(data) != "pngbytes" {
		t.Fatalf("暂存文件内容不对: %q err=%v", data, err)
	}

	failClient := openai.NewClient(option.WithAPIKey("sk-test"), option.WithBaseURL("http://127.0.0.1:1"))
	llm.Client = failClient
	if got := describeAttachment(a); got != visionDescribeFail {
		t.Fatalf("识别失败应提示: %q", got)
	}
	if n := stagingFileCount(t, dir); n != 1 {
		t.Fatalf("识别失败不应影响暂存文件数,得到 %d", n)
	}
}

func TestStagingPruneOldest(t *testing.T) {
	dir := setupMemeDir(t)
	stagingPath := filepath.Join(dir, memeStagingDirName)
	if err := os.MkdirAll(stagingPath, 0o755); err != nil {
		t.Fatalf("建暂存目录失败: %v", err)
	}
	base := time.Now().Add(-24 * time.Hour)
	for i := 0; i < 105; i++ {
		name := filepath.Join(stagingPath, fmt.Sprintf("old%03d.jpg", i))
		if err := os.WriteFile(name, []byte("old"), 0o644); err != nil {
			t.Fatalf("造旧暂存文件失败: %v", err)
		}
		stamp := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(name, stamp, stamp); err != nil {
			t.Fatalf("设旧暂存时间失败: %v", err)
		}
	}
	if got := saveStagingCopy([]byte("newbytes"), "image/jpeg"); got == "" {
		t.Fatalf("暂存新图应成功")
	}
	entries, err := os.ReadDir(stagingPath)
	if err != nil {
		t.Fatalf("读暂存目录失败: %v", err)
	}
	if len(entries) != stagingFileKeep+1 {
		t.Fatalf("清理后应剩 %d 个,得到 %d", stagingFileKeep+1, len(entries))
	}
	for i := 0; i < 15; i++ {
		if _, err := os.Stat(filepath.Join(stagingPath, fmt.Sprintf("old%03d.jpg", i))); !os.IsNotExist(err) {
			t.Fatalf("old%03d 应被删(最旧的先删): err=%v", i, err)
		}
	}
	for i := 15; i < 105; i++ {
		if _, err := os.Stat(filepath.Join(stagingPath, fmt.Sprintf("old%03d.jpg", i))); err != nil {
			t.Fatalf("old%03d 不应被删: %v", i, err)
		}
	}
}

func TestMemeSaveAllBranches(t *testing.T) {
	dir := setupMemeDir(t)
	stagingPath := filepath.Join(dir, memeStagingDirName)
	if err := os.MkdirAll(stagingPath, 0o755); err != nil {
		t.Fatalf("建暂存目录失败: %v", err)
	}
	writeStaging := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(stagingPath, name), []byte(content), 0o644); err != nil {
			t.Fatalf("造暂存文件失败: %v", err)
		}
	}

	writeStaging("abc123def456.jpg", "jpgdata")
	if out := SaveFromStaging("abc123def456.jpg", "开心猫"); out != `{"ok":true,"name":"开心猫.jpg"}` {
		t.Fatalf("收藏应成功并自动补扩展名: %s", out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "开心猫.jpg"))
	if err != nil || string(data) != "jpgdata" {
		t.Fatalf("收藏后库内文件内容不对: %q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(stagingPath, "abc123def456.jpg")); !os.IsNotExist(err) {
		t.Fatalf("收藏后暂存文件应消失: %v", err)
	}

	writeStaging("bbb111222333.gif", "gifdata")
	if out := SaveFromStaging("bbb111222333.gif", "蹦迪蛙.gif"); out != `{"ok":true,"name":"蹦迪蛙.gif"}` {
		t.Fatalf("已带扩展名不应重复追加: %s", out)
	}

	writeStaging("ccc000111222.jpg", "jpgdata2")
	if err := os.WriteFile(filepath.Join(dir, "汪.jpg"), []byte("exist"), 0o644); err != nil {
		t.Fatalf("造库内同名文件失败: %v", err)
	}
	if out := SaveFromStaging("ccc000111222.jpg", "汪.jpg"); out != `{"error":"already saved"}` {
		t.Fatalf("目标已存在应报 already saved: %s", out)
	}
	if _, err := os.Stat(filepath.Join(stagingPath, "ccc000111222.jpg")); err != nil {
		t.Fatalf("already saved 不应动暂存文件: %v", err)
	}

	if out := SaveFromStaging("nope999888.jpg", "汪"); out != `{"error":"staging not found"}` {
		t.Fatalf("暂存不存在应报 staging not found: %s", out)
	}
	if out := SaveFromStaging("../outside.jpg", "汪"); out != `{"error":"staging not found"}` {
		t.Fatalf("暂存路径穿越应拒绝: %s", out)
	}
	for _, bad := range []string{"a/b", "..", `a\..\b`, strings.Repeat("长", 51)} {
		raw, err := json.Marshal(map[string]string{"staging": "ccc000111222.jpg", "name": bad})
		if err != nil {
			t.Fatalf("编码参数失败: %v", err)
		}
		_ = raw
		out := SaveFromStaging("ccc000111222.jpg", bad)
		if out != `{"error":"invalid name"}` {
			t.Fatalf("非法 name %q 应报 invalid name: %s", bad, out)
		}
	}
	if out := SaveFromStaging("ccc000111222.jpg", ""); out != `{"error":"invalid name"}` {
		t.Fatalf("空 name 应报参数错误: %s", out)
	}
	if out := SaveFromStaging("ccc000111222.jpg", "   "); out != `{"error":"invalid name"}` {
		t.Fatalf("纯空白 name 应报 invalid name: %s", out)
	}

	out := SearchMemes("开心猫")
	if !strings.Contains(out, "开心猫.jpg") {
		t.Fatalf("收藏后 meme_search 应能搜到: %s", out)
	}
	if out := QueueMemeForSend("开心猫.jpg"); !strings.Contains(out, `"ok"`) {
		t.Fatalf("收藏后 send_meme 应能发: %s", out)
	}
	DrainQueue()
}

func numOrZero(v any) float64 {
	f, _ := v.(float64)
	return f
}
