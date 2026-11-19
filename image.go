package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/by-yitong/botgo/dto"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"
)

const (
	memeQueueCap        = 2
	memeSearchLimit     = 10
	qqImageMaxBytes     = 10 << 20
	memeDefaultDir      = "./memes"
	memeStagingDirName  = "_staging"
	stagingFileMax      = 100
	stagingFileKeep     = 90
	memeNameMaxRunes    = 50
	stagingNoteText     = "|好图可收藏,暂存名:"
	visionNoModelText   = "[发了一张图片,但当前模型看不了图]"
	visionDownloadFail  = "[图片:下载失败]"
	visionDescribeFail  = "[图片:识别失败]"
	visionPromptText    = "用一句简短的中文描述这张图片的内容"
	visionImageFallback = "image/png"
)

var (
	drawHTTPClient    = &http.Client{Timeout: 120 * time.Second}
	visionHTTPClient  = &http.Client{Timeout: 30 * time.Second}
	memeQueueMu       sync.Mutex
	memeQueueFiles    []string
	drawImageGenerate = generateImageFile
)

func memeDir() string {
	dir := strings.TrimSpace(os.Getenv("MEME_DIR"))
	if dir == "" {
		return memeDefaultDir
	}
	return dir
}

func visionModelName() string {
	return strings.TrimSpace(os.Getenv("VISION_MODEL"))
}

func drawModelName() string {
	if m := strings.TrimSpace(os.Getenv("DRAW_MODEL")); m != "" {
		return m
	}
	return modelName
}

func listMemeNames() ([]string, error) {
	entries, err := os.ReadDir(memeDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		names = append(names, e.Name())
	}
	return names, nil
}

type memeSearchArgs struct {
	Keyword string `json:"keyword"`
}

type memeNameOnly struct {
	Name string `json:"name"`
}

func searchMemes(keyword string) string {
	names, err := listMemeNames()
	if err != nil {
		printToStderr("meme_search 读目录失败: %v", err)
		return `{"error":"db error"}`
	}
	needle := strings.ToLower(keyword)
	matched := make([]string, 0)
	for _, name := range names {
		if strings.Contains(strings.ToLower(name), needle) {
			matched = append(matched, name)
		}
	}
	sort.Strings(matched)
	if len(matched) > memeSearchLimit {
		matched = matched[:memeSearchLimit]
	}
	hits := make([]memeNameOnly, 0, len(matched))
	for _, name := range matched {
		hits = append(hits, memeNameOnly{Name: name})
	}
	b, err := json.Marshal(hits)
	if err != nil {
		printToStderr("meme_search 结果编码失败: %v", err)
		return `{"error":"db error"}`
	}
	return string(b)
}

func memeNameSafe(name string) bool {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, `\`) || strings.Contains(name, "..") {
		return false
	}
	return true
}

func memeFilePath(name string) string {
	return filepath.Join(memeDir(), name)
}

func memeFileExists(name string) bool {
	info, err := os.Stat(memeFilePath(name))
	return err == nil && !info.IsDir()
}

type sendMemeArgs struct {
	Name string `json:"name"`
}

func queueMemeForSend(name string) string {
	if !memeNameSafe(name) {
		return `{"error":"invalid name"}`
	}
	if !memeFileExists(name) {
		return `{"error":"meme not found"}`
	}
	memeQueueMu.Lock()
	defer memeQueueMu.Unlock()
	if len(memeQueueFiles) >= memeQueueCap {
		return `{"error":"too many memes this turn"}`
	}
	memeQueueFiles = append(memeQueueFiles, memeFilePath(name))
	b, err := json.Marshal(map[string]string{"ok": "true", "name": name})
	if err != nil {
		printToStderr("send_meme 结果编码失败: %v", err)
		return `{"error":"db error"}`
	}
	return string(b)
}

func resetMemeQueue() {
	memeQueueMu.Lock()
	defer memeQueueMu.Unlock()
	memeQueueFiles = nil
}

func drainMemeQueue() []string {
	memeQueueMu.Lock()
	defer memeQueueMu.Unlock()
	files := memeQueueFiles
	memeQueueFiles = nil
	return files
}

func enqueueMemePath(path string) bool {
	memeQueueMu.Lock()
	defer memeQueueMu.Unlock()
	if len(memeQueueFiles) >= memeQueueCap {
		return false
	}
	memeQueueFiles = append(memeQueueFiles, path)
	return true
}

type drawArgs struct {
	Prompt string `json:"prompt"`
}

type imageGenResponse struct {
	Data []struct {
		B64JSON string `json:"b64_json"`
		URL     string `json:"url"`
	} `json:"data"`
}

func generateImageFile(prompt string) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("BASE_URL")), "/")
	if baseURL == "" {
		return "", fmt.Errorf("BASE_URL 未配置")
	}
	body, err := json.Marshal(map[string]any{
		"model":  drawModelName(),
		"prompt": prompt,
		"n":      1,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/images/generations", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(os.Getenv("API_KEY")))
	resp, err := drawHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("images API 状态码 %d: %s", resp.StatusCode, string(raw))
	}
	var parsed imageGenResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Data) == 0 {
		return "", fmt.Errorf("images API 未返回图片")
	}
	var data []byte
	if parsed.Data[0].B64JSON != "" {
		data, err = base64.StdEncoding.DecodeString(parsed.Data[0].B64JSON)
		if err != nil {
			return "", err
		}
	} else if parsed.Data[0].URL != "" {
		data, err = downloadImageURL(parsed.Data[0].URL)
		if err != nil {
			return "", err
		}
	} else {
		return "", fmt.Errorf("images API 结果缺 b64_json 和 url")
	}
	dir := memeDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("generated_%d.png", time.Now().UnixNano()))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func downloadImageURL(url string) ([]byte, error) {
	resp, err := drawHTTPClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("下载图片状态码 %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

func runDrawTool(prompt string) string {
	path, err := drawImageGenerate(prompt)
	if err != nil {
		printToStderr("draw 生成失败: %v", err)
		return `{"error":"draw failed"}`
	}
	if !enqueueMemePath(path) {
		printToStderr("draw 生成的图片超出本回合上限,丢弃: %s", path)
		return `{"error":"too many memes this turn"}`
	}
	b, err := json.Marshal(map[string]string{"ok": "true", "file": path})
	if err != nil {
		printToStderr("draw 结果编码失败: %v", err)
		return `{"error":"draw failed"}`
	}
	return string(b)
}

func qqAttachmentContext(attachments []*dto.MessageAttachment) string {
	var parts []string
	for _, a := range attachments {
		if a == nil || strings.TrimSpace(a.URL) == "" {
			continue
		}
		parts = append(parts, describeAttachment(a))
	}
	return strings.Join(parts, "\n")
}

func stagingDir() string {
	return filepath.Join(memeDir(), memeStagingDirName)
}

func stagingExt(contentType string) string {
	mime := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	switch mime {
	case "image/gif":
		return ".gif"
	case "image/png":
		return ".png"
	default:
		return ".jpg"
	}
}

func saveStagingCopy(data []byte, contentType string) string {
	sum := sha1.Sum(data)
	name := hex.EncodeToString(sum[:])[:12] + stagingExt(contentType)
	dir := stagingDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		printToStderr("暂存目录创建失败: %v", err)
		return ""
	}
	pruneStaging(dir)
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err == nil {
		return name
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		printToStderr("暂存图片失败: %v", err)
		return ""
	}
	return name
}

func pruneStaging(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type stagedFile struct {
		name    string
		modTime time.Time
	}
	files := make([]stagedFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, stagedFile{name: e.Name(), modTime: info.ModTime()})
	}
	if len(files) <= stagingFileMax {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.Before(files[j].modTime) })
	for _, f := range files[:len(files)-stagingFileKeep] {
		if err := os.Remove(filepath.Join(dir, f.name)); err != nil {
			printToStderr("清理暂存图片失败: %v", err)
		}
	}
}

func describeAttachment(a *dto.MessageAttachment) string {
	data, err := downloadAttachment(a.URL)
	if err != nil {
		printToStderr("下载图片失败: %v", err)
		return visionDownloadFail
	}
	staging := saveStagingCopy(data, a.ContentType)
	if visionModelName() == "" {
		if staging == "" {
			return visionNoModelText
		}
		return visionNoModelText + stagingNoteText + staging + "]"
	}
	desc, err := describeImage(data, a.ContentType)
	if err != nil {
		printToStderr("识别图片失败: %v", err)
		return visionDescribeFail
	}
	if staging == "" {
		return "[图片:" + strings.TrimSpace(desc) + "]"
	}
	return "[图片:" + strings.TrimSpace(desc) + stagingNoteText + staging + "]"
}

type memeSaveArgs struct {
	Staging string `json:"staging"`
	Name    string `json:"name"`
}

type memeSaveResult struct {
	OK   bool   `json:"ok"`
	Name string `json:"name"`
}

func saveMemeFromStaging(staging, rawName string) string {
	staging = strings.TrimSpace(staging)
	if !memeNameSafe(staging) {
		return `{"error":"staging not found"}`
	}
	stagingPath := filepath.Join(stagingDir(), staging)
	info, err := os.Stat(stagingPath)
	if err != nil || info.IsDir() {
		return `{"error":"staging not found"}`
	}
	name := strings.TrimSpace(rawName)
	if !memeNameSafe(name) || utf8.RuneCountInString(name) > memeNameMaxRunes {
		return `{"error":"invalid name"}`
	}
	ext := filepath.Ext(staging)
	if ext != "" && !strings.HasSuffix(strings.ToLower(name), strings.ToLower(ext)) {
		name += ext
	}
	if err := os.MkdirAll(memeDir(), 0o755); err != nil {
		printToStderr("表情包目录创建失败: %v", err)
		return `{"error":"save failed"}`
	}
	target := memeFilePath(name)
	if _, err := os.Stat(target); err == nil {
		return `{"error":"already saved"}`
	}
	if err := os.Rename(stagingPath, target); err != nil {
		printToStderr("meme_save 收藏失败: %v", err)
		return `{"error":"save failed"}`
	}
	b, err := json.Marshal(memeSaveResult{OK: true, Name: name})
	if err != nil {
		printToStderr("meme_save 结果编码失败: %v", err)
		return `{"error":"db error"}`
	}
	return string(b)
}

func downloadAttachment(url string) ([]byte, error) {
	resp, err := visionHTTPClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("状态码 %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, qqImageMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > qqImageMaxBytes {
		return nil, fmt.Errorf("图片超过 %d 字节", qqImageMaxBytes)
	}
	return data, nil
}

func describeImage(data []byte, contentType string) (string, error) {
	mime := strings.TrimSpace(contentType)
	if mime == "" {
		mime = visionImageFallback
	}
	dataURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	resp, err := llmClient.Responses.New(ctx, responses.ResponseNewParams{
		Model:        visionModelName(),
		Instructions: openai.String(visionPromptText),
		Input: responses.ResponseNewParamsInputUnion{
			OfInputItemList: []responses.ResponseInputItemUnionParam{
				{
					OfMessage: &responses.EasyInputMessageParam{
						Role: responses.EasyInputMessageRoleUser,
						Content: responses.EasyInputMessageContentUnionParam{
							OfInputItemContentList: responses.ResponseInputMessageContentListParam{
								{
									OfInputImage: &responses.ResponseInputImageParam{
										ImageURL: openai.String(dataURL),
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		return "", err
	}
	return resp.OutputText(), nil
}
