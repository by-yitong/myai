package main

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/by-yitong/botgo/constant"
	"github.com/by-yitong/botgo/dto"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"golang.org/x/oauth2"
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
	resetMemeQueue()
	t.Cleanup(resetMemeQueue)
	return dir
}

func TestMemeSearchChineseAndCaseInsensitive(t *testing.T) {
	setupMemeDir(t, "狗00047-真让人头大.jpg", "奥特曼00001-安排.jpg", "CAT-01-happy.png", "dog00002-smile.gif")
	out := runMyTool("meme_search", `{"keyword":"头大"}`)
	if !strings.Contains(out, "狗00047-真让人头大.jpg") {
		t.Fatalf("中文子串应命中: %s", out)
	}
	out = runMyTool("meme_search", `{"keyword":"cat"}`)
	if !strings.Contains(out, "CAT-01-happy.png") || strings.Contains(out, "dog00002-smile.gif") {
		t.Fatalf("大小写不敏感应只命中 CAT: %s", out)
	}
	out = runMyTool("meme_search", `{"keyword":"dog"}`)
	if !strings.Contains(out, "dog00002-smile.gif") || strings.Contains(out, "奥特曼00001-安排.jpg") {
		t.Fatalf("小写关键词应同样命中 dog 文件: %s", out)
	}
	if out := runMyTool("meme_search", `{"keyword":"不存在"}`); out != "[]" {
		t.Fatalf("未命中应返回空数组: %s", out)
	}
	if out := runMyTool("meme_search", `{}`); out != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 keyword 应报参数错误: %s", out)
	}
}

func TestMemeSearchLimitTenAndSorted(t *testing.T) {
	names := make([]string, 0, 15)
	for i := 0; i < 15; i++ {
		names = append(names, "猫"+string(rune('a'+i))+"-喵.jpg")
	}
	setupMemeDir(t, names...)
	out := runMyTool("meme_search", `{"keyword":"喵"}`)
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
	resetMemeQueue()
	t.Cleanup(resetMemeQueue)
	if out := runMyTool("meme_search", `{"keyword":"任意"}`); out != "[]" {
		t.Fatalf("目录不存在应返回空数组: %s", out)
	}
}

func TestSendMemeQueueAndValidation(t *testing.T) {
	setupMemeDir(t, "狗00047-真让人头大.jpg", "cat-02.jpg")
	out := runMyTool("send_meme", `{"name":"狗00047-真让人头大.jpg"}`)
	if !strings.Contains(out, `"ok"`) || !strings.Contains(out, "狗00047-真让人头大.jpg") {
		t.Fatalf("send_meme 入队应返回 ok: %s", out)
	}
	if len(drainMemeQueue()) != 1 {
		t.Fatalf("队列应有 1 张")
	}
	resetMemeQueue()

	for _, bad := range []string{"../secret.jpg", "/etc/passwd", "..", `a\..\b.jpg`, "sub/cat.jpg"} {
		if out := runMyTool("send_meme", `{"name":"`+bad+`"}`); !strings.Contains(out, `"error"`) || strings.Contains(out, "not found") {
			t.Fatalf("路径穿越 %q 应被拒绝: %s", bad, out)
		}
	}
	if out := runMyTool("send_meme", `{"name":"没有这张.jpg"}`); out != `{"error":"meme not found"}` {
		t.Fatalf("不存在应返回 meme not found: %s", out)
	}

	if out := runMyTool("send_meme", `{"name":"狗00047-真让人头大.jpg"}`); !strings.Contains(out, `"ok"`) {
		t.Fatalf("第 1 张应成功: %s", out)
	}
	if out := runMyTool("send_meme", `{"name":"cat-02.jpg"}`); !strings.Contains(out, `"ok"`) {
		t.Fatalf("第 2 张应成功: %s", out)
	}
	if out := runMyTool("send_meme", `{"name":"狗00047-真让人头大.jpg"}`); out != `{"error":"too many memes this turn"}` {
		t.Fatalf("第 3 张应超限: %s", out)
	}
	if len(drainMemeQueue()) != 2 {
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

	out := runMyTool("draw", `{"prompt":"一只猫在打字"}`)
	if !strings.Contains(out, `"ok"`) || !strings.Contains(out, "generated_") {
		t.Fatalf("draw 应成功并返回文件: %s", out)
	}
	queued := drainMemeQueue()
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
	resetMemeQueue()
	t.Cleanup(resetMemeQueue)

	out := runMyTool("draw", `{"prompt":"画个太阳"}`)
	if !strings.Contains(out, `"ok"`) {
		t.Fatalf("url 分支应成功: %s", out)
	}
	queued := drainMemeQueue()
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
	resetMemeQueue()
	t.Cleanup(resetMemeQueue)

	if out := runMyTool("draw", `{"prompt":"x"}`); out != `{"error":"draw failed"}` {
		t.Fatalf("404 应返回 draw failed: %s", out)
	}
	if len(drainMemeQueue()) != 0 {
		t.Fatalf("失败不应入队")
	}
	if out := runMyTool("draw", `{}`); out != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 prompt 应报参数错误: %s", out)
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

func TestAttachmentContextWithoutVisionModel(t *testing.T) {
	t.Setenv("VISION_MODEL", "")
	dir := setupMemeDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("gifbytes"))
	}))
	defer srv.Close()

	img := []byte("gifbytes")
	staging := expectedStagingName(img, "image/gif")
	atts := []*dto.MessageAttachment{{URL: srv.URL + "/a.gif", ContentType: "image/gif", FileName: "a.gif"}}
	want := visionNoModelText + stagingNoteText + staging + "]"
	if got := qqAttachmentContext(atts); got != want {
		t.Fatalf("无 VISION_MODEL 应暂存并标注暂存名: %q", got)
	}
	data, err := os.ReadFile(filepath.Join(dir, memeStagingDirName, staging))
	if err != nil || string(data) != "gifbytes" {
		t.Fatalf("暂存文件内容不对: %q err=%v", data, err)
	}
	stagingPath := filepath.Join(dir, memeStagingDirName, staging)
	fixed := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stagingPath, fixed, fixed); err != nil {
		t.Fatalf("设置修改时间失败: %v", err)
	}
	if got := qqAttachmentContext(atts); got != want {
		t.Fatalf("同图二次收到文案应一致: %q", got)
	}
	if info, err := os.Stat(stagingPath); err != nil || !info.ModTime().Equal(fixed) {
		t.Fatalf("同图二次收到不应重写: %v", err)
	}
	if n := stagingFileCount(t, dir); n != 1 {
		t.Fatalf("暂存目录应只有 1 个文件,得到 %d", n)
	}
	if got := qqTextWithAttachments("你看这个", atts); got != "你看这个\n"+want {
		t.Fatalf("应拼进本回合输入: %q", got)
	}
	if got := qqTextWithAttachments("", atts); got != want {
		t.Fatalf("纯图片消息应以图片上下文作为输入: %q", got)
	}
	if got := qqTextWithAttachments("纯文字", nil); got != "纯文字" {
		t.Fatalf("无附件不应改动文本: %q", got)
	}
	if got := qqAttachmentContext([]*dto.MessageAttachment{{URL: " ", FileName: "b.jpg"}}); got != "" {
		t.Fatalf("空 URL 附件应跳过: %q", got)
	}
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

func TestAttachmentContextDownloadFailure(t *testing.T) {
	t.Setenv("VISION_MODEL", "vision-1")
	dir := setupMemeDir(t)
	orig := visionHTTPClient
	visionHTTPClient = &http.Client{Transport: failingTransport{}}
	defer func() { visionHTTPClient = orig }()

	atts := []*dto.MessageAttachment{{URL: "https://example.test/x.jpg", ContentType: "image/jpeg"}}
	if got := qqAttachmentContext(atts); got != visionDownloadFail {
		t.Fatalf("下载失败应提示: %q", got)
	}
	if n := stagingFileCount(t, dir); n != 0 {
		t.Fatalf("下载失败不应产生暂存,得到 %d 个", n)
	}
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
	origClient := llmClient
	llmClient = openai.NewClient(option.WithAPIKey("sk-test"), option.WithBaseURL(llmSrv.URL))
	defer func() { llmClient = origClient }()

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
	llmClient = failClient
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
	if out := runMyTool("meme_save", `{"staging":"abc123def456.jpg","name":"开心猫"}`); out != `{"ok":true,"name":"开心猫.jpg"}` {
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
	if out := runMyTool("meme_save", `{"staging":"bbb111222333.gif","name":"蹦迪蛙.gif"}`); out != `{"ok":true,"name":"蹦迪蛙.gif"}` {
		t.Fatalf("已带扩展名不应重复追加: %s", out)
	}

	writeStaging("ccc000111222.jpg", "jpgdata2")
	if err := os.WriteFile(filepath.Join(dir, "汪.jpg"), []byte("exist"), 0o644); err != nil {
		t.Fatalf("造库内同名文件失败: %v", err)
	}
	if out := runMyTool("meme_save", `{"staging":"ccc000111222.jpg","name":"汪.jpg"}`); out != `{"error":"already saved"}` {
		t.Fatalf("目标已存在应报 already saved: %s", out)
	}
	if _, err := os.Stat(filepath.Join(stagingPath, "ccc000111222.jpg")); err != nil {
		t.Fatalf("already saved 不应动暂存文件: %v", err)
	}

	if out := runMyTool("meme_save", `{"staging":"nope999888.jpg","name":"汪"}`); out != `{"error":"staging not found"}` {
		t.Fatalf("暂存不存在应报 staging not found: %s", out)
	}
	if out := runMyTool("meme_save", `{"staging":"../outside.jpg","name":"汪"}`); out != `{"error":"staging not found"}` {
		t.Fatalf("暂存路径穿越应拒绝: %s", out)
	}
	for _, bad := range []string{"a/b", "..", `a\..\b`, strings.Repeat("长", 51)} {
		raw, err := json.Marshal(map[string]string{"staging": "ccc000111222.jpg", "name": bad})
		if err != nil {
			t.Fatalf("编码参数失败: %v", err)
		}
		out := runMyTool("meme_save", string(raw))
		if out != `{"error":"invalid name"}` {
			t.Fatalf("非法 name %q 应报 invalid name: %s", bad, out)
		}
	}
	if out := runMyTool("meme_save", `{"staging":"ccc000111222.jpg","name":""}`); out != `{"error":"invalid arguments"}` {
		t.Fatalf("空 name 应报参数错误: %s", out)
	}
	if out := saveMemeFromStaging("ccc000111222.jpg", "   "); out != `{"error":"invalid name"}` {
		t.Fatalf("纯空白 name 应报 invalid name: %s", out)
	}

	if out := runMyTool("meme_save", `{}`); out != `{"error":"invalid arguments"}` {
		t.Fatalf("缺参数应报参数错误: %s", out)
	}

	out := runMyTool("meme_search", `{"keyword":"开心猫"}`)
	if !strings.Contains(out, "开心猫.jpg") {
		t.Fatalf("收藏后 meme_search 应能搜到: %s", out)
	}
	if out := runMyTool("send_meme", `{"name":"开心猫.jpg"}`); !strings.Contains(out, `"ok"`) {
		t.Fatalf("收藏后 send_meme 应能发: %s", out)
	}
	drainMemeQueue()
}

func TestGroupImageOnlyMessageDispatches(t *testing.T) {
	setupQQStore(t)
	t.Setenv("VISION_MODEL", "")
	setupMemeDir(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("picbytes"))
	}))
	defer srv.Close()

	origLLM := qqGroupLLMFn
	gotInput := make(chan string, 4)
	qqGroupLLMFn = func(_, input string) (string, error) {
		gotInput <- input
		return "", nil
	}
	defer func() { qqGroupLLMFn = origLLM }()
	resetQQGroups(t)
	shrinkMergeWindow(t)

	data := &dto.WSGroupATMessageData{
		ID:          "msg-img1",
		Content:     "",
		Author:      &dto.User{ID: "master-openid"},
		GroupID:     "group-1",
		Attachments: []*dto.MessageAttachment{{URL: srv.URL + "/pic.jpg", ContentType: "image/jpeg"}},
	}
	qqDispatchGroup(data, false)
	want := visionNoModelText + stagingNoteText + expectedStagingName([]byte("picbytes"), "image/jpeg") + "]"
	select {
	case input := <-gotInput:
		lines := strings.Split(input, "\n")
		got := strings.TrimPrefix(lines[len(lines)-1], qqGroupSpeakerLabel("master-openid", "", "")+" ")
		if got != want {
			t.Fatalf("纯图片群消息应拼图片上下文: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("纯图片 @ 群消息应进合并判断")
	}
}

func TestUploadRichMediaJSONBase64(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "狗00047-真让人头大.jpg")
	if err := os.WriteFile(path, []byte("jpgdata"), 0o644); err != nil {
		t.Fatalf("造文件失败: %v", err)
	}

	var mu sync.Mutex
	var seen []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		var body struct {
			FileType   int    `json:"file_type"`
			SrvSendMsg bool   `json:"srv_send_msg"`
			FileData   string `json:"file_data"`
		}
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		seen = append(seen, map[string]string{
			"path":      r.URL.Path,
			"auth":      r.Header.Get("Authorization"),
			"file_type": strconv.Itoa(body.FileType),
			"srv":       strconv.FormatBool(body.SrvSendMsg),
			"file_data": body.FileData,
			"raw":       string(raw),
			"commatype": r.Header.Get("Content-Type"),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"file_info":"FILE_INFO_X","ttl":300}`))
	}))
	defer srv.Close()

	origDomain := constant.APIDomain
	constant.APIDomain = srv.URL
	defer func() { constant.APIDomain = origDomain }()

	origToken := qq.tokenSource
	qq.tokenSource = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok-1", TokenType: "QQBot"})
	defer func() { qq.tokenSource = origToken }()
	origSandbox := qq.sandbox
	qq.sandbox = false
	defer func() { qq.sandbox = origSandbox }()

	info, err := uploadRichMediaMultipart(false, "user-1", path)
	if err != nil || info != "FILE_INFO_X" {
		t.Fatalf("C2C 上传应返回 file_info: %q err=%v", info, err)
	}
	info, err = uploadRichMediaMultipart(true, "group-9", path)
	if err != nil || info != "FILE_INFO_X" {
		t.Fatalf("群上传应返回 file_info: %q err=%v", info, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("应有两次上传,得到 %d", len(seen))
	}
	if seen[0]["path"] != "/v2/users/user-1/files" {
		t.Fatalf("C2C 上传路径不对: %s", seen[0]["path"])
	}
	if seen[1]["path"] != "/v2/groups/group-9/files" {
		t.Fatalf("群上传路径不对: %s", seen[1]["path"])
	}
	wantB64 := base64.StdEncoding.EncodeToString([]byte("jpgdata"))
	for _, req := range seen {
		if req["file_type"] != "1" {
			t.Fatalf("file_type 应为 1: %v", req)
		}
		if req["srv"] != "false" {
			t.Fatalf("srv_send_msg 应为 false: %v", req)
		}
		if req["file_data"] != wantB64 || !strings.Contains(req["raw"], wantB64) {
			t.Fatalf("file_data 应为文件内容 base64: %v", req)
		}
		if req["auth"] != "QQBot tok-1" {
			t.Fatalf("Authorization 不对: %s", req["auth"])
		}
		if req["commatype"] != "application/json" {
			t.Fatalf("Content-Type 应是 application/json: %s", req["commatype"])
		}
	}
}

func TestFinishTurnSendsQueuedMemesThenClears(t *testing.T) {
	setupQQStore(t)
	dir := setupMemeDir(t, "a-1.jpg", "b-2.jpg")
	resetMemeQueue()
	t.Cleanup(resetMemeQueue)

	var texts []string
	var media []string
	send := func(text string) error {
		texts = append(texts, text)
		return nil
	}
	sendMedia := func(path string) error {
		media = append(media, path)
		return nil
	}

	qqFinishTurn(send, sendMedia, "sess-1", "", nil)
	if len(media) != 0 {
		t.Fatalf("空队列不应发图: %v", media)
	}

	if out := runMyTool("send_meme", `{"name":"a-1.jpg"}`); !strings.Contains(out, `"ok"`) {
		t.Fatalf("入队失败: %s", out)
	}
	if out := runMyTool("send_meme", `{"name":"b-2.jpg"}`); !strings.Contains(out, `"ok"`) {
		t.Fatalf("入队失败: %s", out)
	}
	qqFinishTurn(send, sendMedia, "sess-1", "看图", nil)
	if len(texts) != 1 || texts[0] != "看图" {
		t.Fatalf("文本应照发: %v", texts)
	}
	if len(media) != 2 || media[0] != filepath.Join(dir, "a-1.jpg") || media[1] != filepath.Join(dir, "b-2.jpg") {
		t.Fatalf("应按序发 2 张图: %v", media)
	}
	qqFinishTurn(send, sendMedia, "sess-1", "再来", nil)
	if len(media) != 2 || len(texts) != 2 {
		t.Fatalf("发完应清空队列: %v %v", media, texts)
	}
}

func TestFinishTurnSkipsOversizeAndContinuesOnError(t *testing.T) {
	setupQQStore(t)
	dir := t.TempDir()
	t.Setenv("MEME_DIR", dir)
	resetMemeQueue()
	t.Cleanup(resetMemeQueue)

	big := filepath.Join(dir, "big.jpg")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), qqImageMaxBytes+1), 0o644); err != nil {
		t.Fatalf("造大文件失败: %v", err)
	}
	okFile := filepath.Join(dir, "ok.jpg")
	if err := os.WriteFile(okFile, []byte("y"), 0o644); err != nil {
		t.Fatalf("造文件失败: %v", err)
	}
	if !enqueueMemePath(big) || !enqueueMemePath(okFile) {
		t.Fatalf("入队失败")
	}

	var media []string
	qqFinishTurn(func(string) error { return nil }, func(path string) error {
		media = append(media, path)
		return errors.New("send fail")
	}, "sess-2", "文本", nil)
	if len(media) != 1 || media[0] != okFile {
		t.Fatalf("超 10MB 应跳过,其余继续: %v", media)
	}
}

func TestPostMediaMessageSendsPlainFileInfo(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		fi := ""
		if media, ok := p["media"].(map[string]any); ok {
			fi, _ = media["file_info"].(string)
		}
		seq := ""
		if v, ok := p["msg_seq"].(float64); ok {
			seq = strconv.FormatFloat(v, 'f', -1, 64)
		}
		mu.Lock()
		bodies = append(bodies, map[string]string{
			"path":     r.URL.Path,
			"msg_type": strconv.FormatFloat(numOrZero(p["msg_type"]), 'f', -1, 64),
			"fileinfo": fi,
			"raw":      string(raw),
			"seq":      seq,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	origDomain := constant.APIDomain
	constant.APIDomain = srv.URL
	defer func() { constant.APIDomain = origDomain }()
	origToken := qq.tokenSource
	qq.tokenSource = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok-1", TokenType: "QQBot"})
	defer func() { qq.tokenSource = origToken }()

	if err := postMediaMessage(false, "user-1", "msg-1", "FILE_INFO_PLAIN"); err != nil {
		t.Fatalf("C2C 发送: %v", err)
	}
	if err := postMediaMessage(true, "group-9", "msg-2", "FILE_INFO_PLAIN"); err != nil {
		t.Fatalf("群发送: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("应发送两条,得到 %d", len(bodies))
	}
	if bodies[0]["path"] != "/v2/users/user-1/messages" || bodies[1]["path"] != "/v2/groups/group-9/messages" {
		t.Fatalf("messages 端点路径错误: %+v", bodies)
	}
	if bodies[0]["msg_type"] != "7" {
		t.Fatalf("msg_type 应为 7: %+v", bodies[0])
	}
	if bodies[0]["fileinfo"] != "FILE_INFO_PLAIN" || bodies[0]["raw"] == "" || strings.Contains(bodies[0]["raw"], "RklMRV9JTkZPX1BMQUlO") {
		t.Fatalf("file_info 必须是明文不被 base64: %+v", bodies[0])
	}
	if bodies[0]["seq"] == "0" {
		t.Fatalf("msg_seq 应递增: %+v", bodies[0])
	}
}

func numOrZero(v any) float64 {
	f, _ := v.(float64)
	return f
}
