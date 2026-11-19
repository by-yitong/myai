package main

import (
	"os"
	"path/filepath"
	"strings"
)

func memoryDir() string {
	if dir := os.Getenv("MEMORY_DIR"); dir != "" {
		return dir
	}
	return "./memory"
}

func corePath() string {
	return filepath.Join(memoryDir(), "core.md")
}

func initMemory() error {
	if err := os.MkdirAll(memoryDir(), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(corePath()); os.IsNotExist(err) {
		return os.WriteFile(corePath(), []byte(defaultCore()), 0o644)
	}
	return nil
}

func defaultCore() string {
	var b strings.Builder
	for _, title := range coreSections {
		b.WriteString("# " + title + "\n\n")
		if title == "我是谁" {
			b.WriteString(birthText + "\n\n")
		}
	}
	return b.String()
}

func readCore() string {
	data, err := os.ReadFile(corePath())
	if err != nil {
		printToStderr("读取 core.md 失败: %v", err)
		return ""
	}
	return string(data)
}

func readCoreSection(title string) string {
	in := false
	var body []string
	for _, line := range strings.Split(readCore(), "\n") {
		if isSectionHeading(line, title) {
			in = true
			continue
		}
		if in && isAnyHeading(line) {
			break
		}
		if in {
			body = append(body, line)
		}
	}
	return strings.TrimSpace(strings.Join(body, "\n"))
}

func updateCoreSection(title, body string) error {
	lines := strings.Split(readCore(), "\n")
	var out []string
	replaced := false
	for i := 0; i < len(lines); i++ {
		if !replaced && isSectionHeading(lines[i], title) {
			out = append(out, lines[i], "", body, "")
			for i++; i < len(lines) && !isAnyHeading(lines[i]); i++ {
			}
			replaced = true
			i--
			continue
		}
		out = append(out, lines[i])
	}
	if !replaced {
		out = append(out, "", "# "+title, "", body)
	}
	return os.WriteFile(corePath(), []byte(strings.Join(out, "\n")), 0o644)
}

func isSectionHeading(line, title string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "# ") {
		return false
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmed, "# ")) == title
}

func isAnyHeading(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "# ")
}
