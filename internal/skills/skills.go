package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	nameMaxRunes    = 64
	descMaxRunes    = 200
	contentMaxRunes = 10000
	listMax         = 50
	skillFileName   = "SKILL.md"
)

type Skill struct {
	Name        string
	Description string
	Content     string
	FilePath    string
}

func Dir() string {
	dir := strings.TrimSpace(os.Getenv("SKILL_DIR"))
	if dir == "" {
		return "./skills"
	}
	return dir
}

func Load() ([]Skill, error) {
	dir := Dir()
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	list := make([]Skill, 0)
	for _, e := range entries {
		if e.IsDir() {
			p := filepath.Join(dir, e.Name(), skillFileName)
			if st, statErr := os.Stat(p); statErr == nil && !st.IsDir() {
				if s, perr := parseFile(p); perr == nil {
					list = append(list, s)
				}
			}
			continue
		}
		if !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		if s, perr := parseFile(filepath.Join(dir, e.Name())); perr == nil {
			list = append(list, s)
		}
	}
	if len(list) > listMax {
		list = list[:listMax]
	}
	return list, nil
}

func parseFile(path string) (Skill, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, err
	}
	name, desc, body := splitFrontmatter(string(data))
	if name == "" {
		base := filepath.Base(path)
		name = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return Skill{Name: name, Description: desc, Content: body, FilePath: path}, nil
}

func splitFrontmatter(s string) (name, desc, body string) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "---") {
		return "", "", s
	}
	rest := strings.TrimPrefix(s, "---")
	rest = strings.TrimPrefix(rest, "\r\n")
	rest = strings.TrimPrefix(rest, "\n")
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return "", "", s
	}
	front := rest[:idx]
	body = strings.TrimSpace(rest[idx+len("\n---"):])
	for _, line := range strings.Split(front, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "name:"):
			name = unquote(strings.TrimSpace(strings.TrimPrefix(line, "name:")))
		case strings.HasPrefix(line, "description:"):
			desc = unquote(strings.TrimSpace(strings.TrimPrefix(line, "description:")))
		}
	}
	return name, desc, body
}

func unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`)
	}
	return s
}

func Prompt() string {
	list, err := Load()
	if err != nil || len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("可用的技能(任务和某技能的描述对得上时,先用 read_skill 按名字加载它的正文,再照着做;对不上就不用加载):\n")
	for _, s := range list {
		b.WriteString("- " + s.Name)
		if s.Description != "" {
			b.WriteString(": " + s.Description)
		}
		b.WriteString("\n")
	}
	return b.String() + "\n"
}

func Read(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("empty name")
	}
	list, err := Load()
	if err != nil {
		return "", err
	}
	for _, s := range list {
		if s.Name == name {
			return s.Content, nil
		}
	}
	return "", fmt.Errorf("skill not found")
}

func Save(name, description, content string) (string, error) {
	name = sanitizeName(name)
	if name == "" {
		return "", fmt.Errorf("invalid name")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return "", fmt.Errorf("empty content")
	}
	if utf8.RuneCountInString(content) > contentMaxRunes {
		return "", fmt.Errorf("content too long")
	}
	desc := strings.TrimSpace(description)
	if utf8.RuneCountInString(desc) > descMaxRunes {
		desc = string([]rune(desc)[:descMaxRunes])
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("---\nname: " + name + "\n")
	if desc != "" {
		b.WriteString("description: " + yamlQuote(desc) + "\n")
	}
	b.WriteString("---\n\n" + content + "\n")
	path := filepath.Join(Dir(), name+".md")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return name, nil
}

func Delete(name string) error {
	name = sanitizeName(name)
	if name == "" {
		return fmt.Errorf("invalid name")
	}
	dir := Dir()
	dirSkill := filepath.Join(dir, name)
	if info, err := os.Stat(dirSkill); err == nil && info.IsDir() {
		return os.RemoveAll(dirSkill)
	}
	path := filepath.Join(dir, name+".md")
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("skill not found")
	}
	return os.Remove(path)
}

func sanitizeName(name string) string {
	var b strings.Builder
	runes := 0
	lastDash := false
	for _, r := range strings.TrimSpace(name) {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_') {
			r = '-'
		}
		if r == '-' {
			if lastDash || runes == 0 {
				continue
			}
			lastDash = true
		} else {
			lastDash = false
		}
		b.WriteRune(r)
		runes++
		if runes >= nameMaxRunes {
			break
		}
	}
	return strings.Trim(b.String(), "-_")
}

func yamlQuote(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}
