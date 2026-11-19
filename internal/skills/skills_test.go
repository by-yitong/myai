package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SKILL_DIR", dir)
	return dir
}

func writeSkill(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMissingDir(t *testing.T) {
	withDir(t)
	list, err := Load()
	if err != nil {
		t.Fatalf("Load 报错: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("期望空列表,得到 %d", len(list))
	}
}

func TestLoadBothLayouts(t *testing.T) {
	dir := withDir(t)
	writeSkill(t, filepath.Join(dir, "flat.md"), "---\nname: flat\ndescription: 平铺技能\n---\n\n正文A\n")
	writeSkill(t, filepath.Join(dir, "boxed", "SKILL.md"), "---\nname: boxed\ndescription: 目录技能\n---\n\n正文B\n")
	writeSkill(t, filepath.Join(dir, "ignored.txt"), "不是技能")

	list, err := Load()
	if err != nil {
		t.Fatalf("Load 报错: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("期望 2 个技能,得到 %d: %+v", len(list), list)
	}
	byName := map[string]Skill{}
	for _, s := range list {
		byName[s.Name] = s
	}
	if byName["flat"].Content != "正文A" || byName["flat"].Description != "平铺技能" {
		t.Fatalf("flat 解析错误: %+v", byName["flat"])
	}
	if byName["boxed"].Content != "正文B" {
		t.Fatalf("boxed 解析错误: %+v", byName["boxed"])
	}
}

func TestSplitFrontmatterFallbacks(t *testing.T) {
	name, desc, body := splitFrontmatter("没有 frontmatter 的正文")
	if name != "" || desc != "" || body != "没有 frontmatter 的正文" {
		t.Fatalf("无 frontmatter 解析错误: %q %q %q", name, desc, body)
	}
	name, desc, body = splitFrontmatter("---\nname: 只有开头\n")
	if name != "" || body == "" {
		t.Fatalf("缺结束分隔应整体当正文: %q %q", name, body)
	}
	name, desc, body = splitFrontmatter("---\nname: \"带引号\"\ndescription: a\"b\n---\n正文")
	if name != "带引号" || desc != `a"b` || body != "正文" {
		t.Fatalf("引号解析错误: %q %q %q", name, desc, body)
	}
}

func TestParseFileFallsBackToFileName(t *testing.T) {
	dir := withDir(t)
	writeSkill(t, filepath.Join(dir, "无frontmatter.md"), "直接正文")
	list, err := Load()
	if err != nil {
		t.Fatalf("Load 报错: %v", err)
	}
	if len(list) != 1 || list[0].Name != "无frontmatter" {
		t.Fatalf("应回退文件名: %+v", list)
	}
}

func TestPromptEmptyWhenNoSkills(t *testing.T) {
	withDir(t)
	if Prompt() != "" {
		t.Fatalf("无技能时索引应为空")
	}
}

func TestPromptListsNamesAndDescriptions(t *testing.T) {
	dir := withDir(t)
	writeSkill(t, filepath.Join(dir, "a.md"), "---\nname: joke\ndescription: 讲笑话的套路\n---\n\n正文")
	p := Prompt()
	if !strings.Contains(p, "read_skill") || !strings.Contains(p, "joke") || !strings.Contains(p, "讲笑话的套路") {
		t.Fatalf("索引缺关键字段: %q", p)
	}
}

func TestReadSkill(t *testing.T) {
	dir := withDir(t)
	writeSkill(t, filepath.Join(dir, "joke.md"), "---\nname: joke\n---\n\n笑话正文")
	if _, err := Read("joke"); err != nil {
		t.Fatalf("Read 报错: %v", err)
	}
	if _, err := Read("不存在"); err == nil {
		t.Fatalf("未知技能应报错")
	}
	if _, err := Read(""); err == nil {
		t.Fatalf("空名应报错")
	}
}

func TestSaveAndReload(t *testing.T) {
	dir := withDir(t)
	name, err := Save("早报", "早安播报的做法", "第一步:问候")
	if err != nil {
		t.Fatalf("Save 报错: %v", err)
	}
	if name != "早报" {
		t.Fatalf("名字被误改: %q", name)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "早报.md"))
	if err != nil {
		t.Fatalf("文件未落盘: %v", err)
	}
	if !strings.Contains(string(raw), `description: "早安播报的做法"`) {
		t.Fatalf("frontmatter 格式错误: %s", raw)
	}
	list, err := Load()
	if err != nil {
		t.Fatalf("Load 报错: %v", err)
	}
	if len(list) != 1 || list[0].Name != "早报" || list[0].Content != "第一步:问候" {
		t.Fatalf("保存后重载失败: %+v", list)
	}
	if _, err := Save("早报", "", "新版本正文"); err != nil {
		t.Fatalf("同名更新报错: %v", err)
	}
	got, err := Read("早报")
	if err != nil || got != "新版本正文" {
		t.Fatalf("同名应覆盖: %q %v", got, err)
	}
}

func TestSaveRejectsBadInput(t *testing.T) {
	withDir(t)
	if _, err := Save("///", "", "x"); err == nil {
		t.Fatalf("纯符号名应拒绝")
	}
	if _, err := Save("ok", "", "  "); err == nil {
		t.Fatalf("空正文应拒绝")
	}
}

func TestDeleteSkill(t *testing.T) {
	dir := withDir(t)
	if _, err := Save("joke", "", "x"); err != nil {
		t.Fatal(err)
	}
	if err := Delete("joke"); err != nil {
		t.Fatalf("删除报错: %v", err)
	}
	if err := Delete("joke"); err == nil {
		t.Fatalf("重复删除应报错")
	}
	writeSkill(t, filepath.Join(dir, "boxed", "SKILL.md"), "---\nname: boxed\n---\n\nx")
	if err := Delete("boxed"); err != nil {
		t.Fatalf("目录型删除报错: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "boxed")); !os.IsNotExist(err) {
		t.Fatalf("目录应被整体删除")
	}
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		" 早报 ":       "早报",
		"morning/news": "morning-news",
		"../../etc":    "etc",
		"a  b":         "a-b",
		"---x---":      "x",
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Fatalf("sanitizeName(%q)=%q, 期望 %q", in, got, want)
		}
	}
	long := strings.Repeat("长", 100)
	if got := sanitizeName(long); got != strings.Repeat("长", 64) {
		t.Fatalf("超长名未截断: %d", len([]rune(got)))
	}
}
