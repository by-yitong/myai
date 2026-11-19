package store

import (
	"os"
	"strconv"
	"strings"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"myai/internal/logx"
)

type Memory struct {
	ID           uint `gorm:"primaryKey"`
	CreatedAt    time.Time
	Type         string
	Source       string
	Content      string
	Tags         string
	FollowUpAt   *time.Time
	Status       string
	SupersededBy *uint
}

func (Memory) TableName() string { return "memories" }

type Session struct {
	ID        uint   `gorm:"primaryKey"`
	SessionID string `gorm:"index"`
	GroupID   string
	Role      string
	Content   string
	CreatedAt time.Time
}

func (Session) TableName() string { return "sessions" }

type Outbox struct {
	ID        uint `gorm:"primaryKey"`
	Content   string
	CreatedAt time.Time
	SentAt    *time.Time
}

func (Outbox) TableName() string { return "outbox" }

type Todo struct {
	ID        uint `gorm:"primaryKey"`
	CreatedAt time.Time
	Content   string
	Status    string
	DueAt     *time.Time
	DoneAt    *time.Time
	Note      string
}

func (Todo) TableName() string { return "todos" }

type Schedule struct {
	ID        uint `gorm:"primaryKey"`
	CreatedAt time.Time
	Content   string
	Repeat    string
	NextRunAt time.Time
	LastRunAt *time.Time
	Status    string
}

func (Schedule) TableName() string { return "schedules" }

type Setting struct {
	Key   string `gorm:"primaryKey"`
	Value string
}

func (Setting) TableName() string { return "settings" }

var db *gorm.DB

func DB() *gorm.DB { return db }

func Init() error {
	path := os.Getenv("DB_PATH")
	if path == "" {
		path = "./myai.db"
	}
	g, err := gorm.Open(sqlite.Open(path), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return err
	}
	db = g
	return db.AutoMigrate(&Memory{}, &Session{}, &Outbox{}, &Todo{}, &Schedule{}, &Setting{})
}

func GetSetting(key, def string) string {
	if db == nil {
		return def
	}
	var s Setting
	if err := db.Where("`key` = ?", key).First(&s).Error; err != nil {
		return def
	}
	return s.Value
}

func SetSetting(key, value string) error {
	if db == nil {
		return nil
	}
	return db.Save(&Setting{Key: key, Value: value}).Error
}

func CreateMemory(m *Memory) error {
	return db.Create(m).Error
}

func SearchMemories(query string, limit int) ([]Memory, error) {
	var list []Memory
	like := "%" + query + "%"
	err := db.Where("status = ? AND (content LIKE ? OR tags LIKE ?)", "active", like, like).
		Order("created_at DESC").Limit(limit).Find(&list).Error
	return list, err
}

func ActiveSelfReactions() ([]Memory, error) {
	var list []Memory
	err := db.Where("type = ? AND status = ?", "自我反应", "active").
		Order("created_at ASC").Find(&list).Error
	return list, err
}

func RecentActiveMemories(limit int) ([]Memory, error) {
	var list []Memory
	err := db.Where("status = ?", "active").
		Order("created_at DESC").Limit(limit).Find(&list).Error
	return list, err
}

func DueMemories(now time.Time) ([]Memory, error) {
	var list []Memory
	err := db.Where("status = ? AND follow_up_at IS NOT NULL AND follow_up_at <= ?", "active", now).
		Order("follow_up_at ASC").Find(&list).Error
	return list, err
}

func SetMemoryStatus(id uint, status string, supersededBy *uint) error {
	return db.Model(&Memory{}).Where("id = ?", id).
		Updates(map[string]any{"status": status, "superseded_by": supersededBy}).Error
}

func ClearFollowUps(ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	return db.Model(&Memory{}).Where("id IN ?", ids).Update("follow_up_at", nil).Error
}

func LogSession(sessionID, role, content string) {
	LogSessionGroup(sessionID, "", role, content)
}

func LogSessionGroup(sessionID, groupID, role, content string) {
	if db == nil {
		return
	}
	if err := db.Create(&Session{SessionID: sessionID, GroupID: groupID, Role: role, Content: content}).Error; err != nil {
		logx.PrintToStderr("记录会话流水失败: %v", err)
	}
}

func GroupRecentUserLines(groupID string, limit int) ([]string, error) {
	var rows []string
	err := db.Model(&Session{}).
		Where("group_id = ? AND role = ?", groupID, "user").
		Order("id DESC").Limit(limit).
		Pluck("content", &rows).Error
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

func GroupRecentAssistantLines(groupID string, limit int) ([]string, error) {
	var rows []string
	err := db.Model(&Session{}).
		Where("group_id = ? AND role = ?", groupID, "assistant").
		Order("id DESC").Limit(limit).
		Pluck("content", &rows).Error
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

func LatestSessionID() string {
	var s Session
	if err := db.Order("id DESC").First(&s).Error; err != nil {
		return ""
	}
	return s.SessionID
}

func SessionTranscript(sessionID string) []Session {
	if sessionID == "" {
		return nil
	}
	var list []Session
	if err := db.Where("session_id = ?", sessionID).Order("id ASC").Find(&list).Error; err != nil {
		logx.PrintToStderr("读取会话流水失败: %v", err)
		return nil
	}
	return list
}

func CountOutboxSentBetween(start, end time.Time) int64 {
	var n int64
	if err := db.Model(&Outbox{}).Where("sent_at >= ? AND sent_at < ?", start, end).Count(&n).Error; err != nil {
		logx.PrintToStderr("统计 outbox 失败: %v", err)
	}
	return n
}

func PendingOutbox() ([]Outbox, error) {
	var list []Outbox
	err := db.Where("sent_at IS NULL").Order("id ASC").Find(&list).Error
	return list, err
}

func AddOutbox(content string, sentAt *time.Time) error {
	return db.Create(&Outbox{Content: content, SentAt: sentAt}).Error
}

func MarkOutboxSent(ids []uint, sentAt time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	return db.Model(&Outbox{}).Where("id IN ?", ids).Update("sent_at", sentAt).Error
}

func CreateTodo(td *Todo) error {
	return db.Create(td).Error
}

func OverdueTodos(now time.Time) ([]Todo, error) {
	var list []Todo
	err := db.Where("status = ? AND due_at IS NOT NULL AND due_at <= ?", "open", now).
		Order("due_at ASC").Find(&list).Error
	return list, err
}

func DatedTodos(limit int) ([]Todo, error) {
	var list []Todo
	err := db.Where("status = ? AND due_at IS NOT NULL", "open").
		Order("due_at ASC").Limit(limit).Find(&list).Error
	return list, err
}

func ListTodos(includeDone bool, limit int) ([]Todo, error) {
	var open []Todo
	if err := db.Where("status = ?", "open").
		Order("CASE WHEN due_at IS NULL THEN 1 ELSE 0 END, due_at ASC, id ASC").
		Limit(limit).Find(&open).Error; err != nil {
		return nil, err
	}
	if !includeDone || len(open) >= limit {
		return open, nil
	}
	var finished []Todo
	if err := db.Where("status IN ?", []string{"done", "dropped"}).
		Order("done_at DESC").Limit(limit - len(open)).Find(&finished).Error; err != nil {
		return nil, err
	}
	return append(open, finished...), nil
}

func FinishTodo(id uint, note string, doneAt time.Time) (bool, error) {
	res := db.Model(&Todo{}).Where("id = ? AND status = ?", id, "open").
		Updates(map[string]any{"status": "done", "done_at": doneAt, "note": note})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func CreateSchedule(s *Schedule) error {
	return db.Create(s).Error
}

func DueSchedules(now time.Time) ([]Schedule, error) {
	var list []Schedule
	err := db.Where("status = ? AND next_run_at <= ?", "active", now).
		Order("next_run_at ASC").Find(&list).Error
	return list, err
}

func ListSchedules(limit int) ([]Schedule, error) {
	var list []Schedule
	err := db.Order("CASE WHEN status = 'active' THEN 0 ELSE 1 END, next_run_at ASC, id ASC").
		Limit(limit).Find(&list).Error
	return list, err
}

func DeleteSchedule(id uint) (bool, error) {
	res := db.Where("id = ?", id).Delete(&Schedule{})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func NextDailyAt(at, now time.Time) time.Time {
	for !at.After(now) {
		at = at.Add(24 * time.Hour)
	}
	return at
}

func AdvanceSchedule(s *Schedule, now time.Time) error {
	if s.Repeat != "daily" {
		return db.Model(&Schedule{}).Where("id = ?", s.ID).
			Updates(map[string]any{"last_run_at": now, "status": "done"}).Error
	}
	next := NextDailyAt(s.NextRunAt, now)
	return db.Model(&Schedule{}).Where("id = ?", s.ID).
		Updates(map[string]any{"last_run_at": now, "next_run_at": next}).Error
}

func GroupSearchUserLines(groupID, keyword string, limit int) ([]string, error) {
	q := db.Model(&Session{}).Where("group_id = ? AND role = ?", groupID, "user")
	if keyword != "" {
		q = q.Where("content LIKE ?", "%"+keyword+"%")
	}
	var rows []string
	err := q.Order("id DESC").Limit(limit).Pluck("content", &rows).Error
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

const (
	SettingSayLimit     = "say_daily_limit"
	SettingUnreadStreak = "unread_streak"
	SettingMasterStatus = "master_status"
	SettingStatusNote   = "master_status_note"
	SayLimitDefault     = 2
	UnreadStreakStop    = 2
)

func SayDailyLimit() int {
	v, err := strconv.Atoi(strings.TrimSpace(GetSetting(SettingSayLimit, "")))
	if err != nil || v < 0 || v > 50 {
		return SayLimitDefault
	}
	return v
}

func UnreadStreak() int {
	v, err := strconv.Atoi(strings.TrimSpace(GetSetting(SettingUnreadStreak, "")))
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func BumpUnreadStreak() {
	_ = SetSetting(SettingUnreadStreak, strconv.Itoa(UnreadStreak()+1))
}

func ResetUnreadStreak() {
	if GetSetting(SettingUnreadStreak, "") == "0" {
		return
	}
	_ = SetSetting(SettingUnreadStreak, "0")
}

func MasterSleeping() bool {
	return strings.TrimSpace(GetSetting(SettingMasterStatus, "")) == "睡觉"
}

func MasterStatusText() string {
	status := strings.TrimSpace(GetSetting(SettingMasterStatus, ""))
	if status == "" {
		return "无特别状态"
	}
	if note := strings.TrimSpace(GetSetting(SettingStatusNote, "")); note != "" {
		return status + "(" + note + ")"
	}
	return status
}

func ClearMasterStatus() {
	_ = SetSetting(SettingMasterStatus, "")
	_ = SetSetting(SettingStatusNote, "")
}
