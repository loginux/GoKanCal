package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// 恢复上传的大小上限；局域网自用，100MB 足够覆盖几十万条任务
const maxRestoreBytes = 100 << 20

// Project 项目
type Project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	DeletedAt string `json:"deletedAt,omitempty"` // 非空 = 在回收站里
}

// Repeat 循环规则
type Repeat struct {
	Freq     string `json:"freq"`     // none | daily | weekly | monthly | yearly
	Every    int    `json:"every"`    // 每 N 天/周/月/年
	Weekdays []int  `json:"weekdays"` // 1=周一 .. 7=周日，仅 weekly 有效
	Until    string `json:"until"`    // 结束日期 YYYY-MM-DD，空=不限
}

// Task 待办
type Task struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	Desc      string `json:"desc"`
	Status    string `json:"status"`   // todo | doing | paused | done
	Priority  string `json:"priority"` // high | mid | low
	Due       string `json:"due"`      // YYYY-MM-DD
	DueTime   string `json:"dueTime"`  // HH:MM
	Repeat    Repeat `json:"repeat"`
	SeriesID  string `json:"seriesId,omitempty"` // 同一循环的历次共享；一次性任务为空
	CreatedAt string `json:"createdAt"`
	DoneAt    string `json:"doneAt,omitempty"`
	Rolled    bool   `json:"rolled,omitempty"`
	DeletedAt string `json:"deletedAt,omitempty"` // 非空 = 在回收站里
}

// Trash 回收站：软删除的数据，可恢复，也可清空彻底删除
type Trash struct {
	Projects []Project `json:"projects"`
	Tasks    []Task    `json:"tasks"`
}

// State 全量数据
type State struct {
	Projects    []Project `json:"projects"`
	Tasks       []Task    `json:"tasks"`
	Seq         int       `json:"seq"`
	ArchiveDays int       `json:"archiveDays"` // 已完成超过多少天自动归档；0 = 不归档
	WarnHours   int       `json:"warnHours"`   // 截止前多少小时内标"临近"
	WarnDays    int       `json:"warnDays"`    // 截止前多少天内标"注意"
	DefaultView string    `json:"defaultView"` // 打开时默认视图：list（任务页）| calendar
	Trash       *Trash    `json:"trash,omitempty"`
}

// Settings 可局部更新的配置：字段为 nil 表示不改
type Settings struct {
	ArchiveDays *int    `json:"archiveDays"`
	WarnHours   *int    `json:"warnHours"`
	WarnDays    *int    `json:"warnDays"`
	DefaultView *string `json:"defaultView"`
}

// Spawn 循环任务完成时自动生成的下一次
type Spawn struct {
	Due     string `json:"due"`
	DueTime string `json:"dueTime"`
	Title   string `json:"title"`
}

// Snapshot 一次请求的返回：全量数据 + 可选的下一次信息
type Snapshot struct {
	State
	Spawned *Spawn `json:"spawned,omitempty"`
}

var errNotFound = errors.New("记录不存在")

// Store SQLite 存储。单写者，所有写操作串行化。
type Store struct {
	mu   sync.Mutex
	db   *sql.DB
	path string
}

const dateLayout = "2006-01-02"

func today() string { return time.Now().Format(dateLayout) }

// 建表语句逐条执行：部分 SQLite 驱动不支持一次 Exec 里带多条语句
var schemaStmts = []string{
	`CREATE TABLE IF NOT EXISTS meta (
		k TEXT PRIMARY KEY,
		v TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS projects (
		id         TEXT PRIMARY KEY,
		name       TEXT NOT NULL,
		color      TEXT NOT NULL DEFAULT '#8A8A83',
		created_at TEXT NOT NULL DEFAULT '',
		deleted_at TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS tasks (
		id          TEXT PRIMARY KEY,
		project_id  TEXT NOT NULL,
		title       TEXT NOT NULL,
		descr       TEXT NOT NULL DEFAULT '',
		status      TEXT NOT NULL DEFAULT 'todo',
		priority    TEXT NOT NULL DEFAULT 'mid',
		due         TEXT NOT NULL DEFAULT '',
		due_time    TEXT NOT NULL DEFAULT '',
		repeat_rule TEXT NOT NULL DEFAULT '',
		series_id   TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL DEFAULT '',
		done_at     TEXT NOT NULL DEFAULT '',
		rolled      INTEGER NOT NULL DEFAULT 0,
		deleted_at  TEXT NOT NULL DEFAULT ''
	)`,
	`INSERT OR IGNORE INTO meta(k, v) VALUES ('seq', '100')`,
	`INSERT OR IGNORE INTO meta(k, v) VALUES ('archive_days', '30')`,
	`INSERT OR IGNORE INTO meta(k, v) VALUES ('warn_hours', '24')`,
	`INSERT OR IGNORE INTO meta(k, v) VALUES ('warn_days', '3')`,
	`INSERT OR IGNORE INTO meta(k, v) VALUES ('default_view', 'board')`,
}

// alterStmts 老库补列。必须跑在"建表"之后、"建索引"之前：
// 新库的 CREATE TABLE 已含这些列，跑 ALTER 会报 duplicate column，忽略即可；
// 老库没这列，索引语句直接跑会报 no such column，所以顺序不能颠倒。
var alterStmts = []string{
	`ALTER TABLE tasks ADD COLUMN series_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE tasks ADD COLUMN deleted_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE projects ADD COLUMN deleted_at TEXT NOT NULL DEFAULT ''`,
}

// viewStmts 读出口：所有"活数据"的查询都走这两个视图，而不是裸表。
//
// 软删除最大的风险是漏加过滤条件，导致看板里看不见、归档里也没有的"幽灵任务"。
// 用视图把过滤条件收敛到一处：读走 *_live，写走裸表。若误把写语句指到视图，
// SQLite 会直接报错（视图不可写），比静默出错好得多。
//
// 视图没有 rowid，所以把裸表的 rowid 以 _rid 别名带出来，供 ORDER BY 保持插入顺序
// （卡片顺序要稳定，不能按 id 字典序排——t99 会排到 t100 后面）。
// 注意：必须排在 alterStmts 之后执行，否则旧库还没有 deleted_at 列。
var viewStmts = []string{
	`CREATE VIEW projects_live AS
		SELECT rowid AS _rid, * FROM projects WHERE deleted_at = ''`,
	`CREATE VIEW tasks_live AS
		SELECT rowid AS _rid, * FROM tasks WHERE deleted_at = ''`,
}

// viewVer 视图定义版本。改了 viewStmts 就 +1，启动时会重建视图；
// 版本一致则不碰 sqlite_master（避免每次启动都写库）。
const viewVer = "1"

// indexStmts 索引放在补列之后建，避免老库缺列时整个启动失败
var indexStmts = []string{
	`CREATE INDEX IF NOT EXISTS idx_tasks_project ON tasks(project_id)`,
	`CREATE INDEX IF NOT EXISTS idx_tasks_due     ON tasks(due)`,
	`CREATE INDEX IF NOT EXISTS idx_tasks_status  ON tasks(status)`,
	`CREATE INDEX IF NOT EXISTS idx_tasks_series  ON tasks(series_id)`,
}

// openDB 建连接。DSN 里的 pragma 统一在这里加
func openDB(path string) (*sql.DB, error) {
	// Windows 路径里的反斜杠会让 file: URI 解析出错，统一转成正斜杠
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "file:") {
		p = "file:" + p
	}
	dsn := p +
		"?_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=foreign_keys(1)"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite 只允许一个写者，连接数锁成 1 可彻底避免 SQLITE_BUSY
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	return db, nil
}

// OpenStore 打开数据库，首次运行建表（不再播种示例数据）
func OpenStore(path string) (*Store, error) {
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	for _, stmt := range schemaStmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("建表失败: %w", err)
		}
	}
	// 老库补列：ALTER 在列已存在时会报错，忽略即可
	for _, col := range alterStmts {
		s.db.Exec(col)
	}
	// 视图依赖 deleted_at，必须在上面的补列之后建；
	// 用 meta.views_ver 做版本控制，只有视图定义变了才重建（避免每次启动写库）
	var vv string
	needBuild := s.db.QueryRow(`SELECT v FROM meta WHERE k = 'views_ver'`).Scan(&vv) != nil || vv != viewVer
	if needBuild {
		s.db.Exec(`DROP VIEW IF EXISTS tasks_live`)
		s.db.Exec(`DROP VIEW IF EXISTS projects_live`)
		for _, stmt := range viewStmts {
			if _, err := s.db.Exec(stmt); err != nil {
				return fmt.Errorf("建视图失败: %w", err)
			}
		}
		if _, err := s.db.Exec(`INSERT INTO meta(k, v) VALUES('views_ver', ?)
			ON CONFLICT(k) DO UPDATE SET v = excluded.v`, viewVer); err != nil {
			return fmt.Errorf("记录视图版本失败: %w", err)
		}
	}
	for _, stmt := range indexStmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("建索引失败: %w", err)
		}
	}

	if err := s.backfillSeries(); err != nil {
		return err
	}
	// 恢复进来的库、手工拷进来的库都可能带脏字段，统一洗一遍。
	// 但不要每次启动都全表扫（嵌入式/TF 卡场景下这是无意义读+潜在写）：
	// 用 meta.sanitize_ver 做幂等，只有版本号变化（=校验规则升级）才真正扫一遍。
	return s.sanitizeAll()
}

// backfillSeries 给历史上没归组的循环任务建组。
//
// 老数据没有系列概念，只能靠"项目 + 标题 + 规则"三件套推测哪些是同一串。
// 推断有误伤的可能（同项目下同名同规则的两条独立任务会被并成一组），
// 但这比"每条各自成组"有用得多——否则"删除整串"对历史数据永远只删到一条。
//
// 只跑一次，用 meta.series_backfill 标记；跑之前先清掉上一版"按单条分配"的组，
// 多成员的组不动，避免覆盖真实使用中产生的系列。
func (s *Store) backfillSeries() error {
	var done string
	if err := s.db.QueryRow(`SELECT v FROM meta WHERE k = 'series_backfill'`).Scan(&done); err == nil && done == "2" {
		return nil
	}

	if _, err := s.db.Exec(`UPDATE tasks SET series_id = ''
		WHERE series_id = 's' || substr(id, 2)
		  AND series_id IN (SELECT series_id FROM tasks GROUP BY series_id HAVING COUNT(*) = 1)`); err != nil {
		return err
	}

	rows, err := s.db.Query(`SELECT id, project_id, title, repeat_rule FROM tasks WHERE series_id = ''`)
	if err != nil {
		return err
	}
	type row struct{ id, project, title, rule string }
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.project, &r.title, &r.rule); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// key -> 该组所有任务 id
	groups := map[string][]string{}
	for _, r := range list {
		var rep Repeat
		if r.rule != "" {
			json.Unmarshal([]byte(r.rule), &rep)
		}
		if rep.Freq == "" || rep.Freq == "none" {
			continue // 一次性任务不归组
		}
		rep = normalizeRepeat(rep)
		key := r.project + "\x00" + r.title + "\x00" + fmt.Sprintf("%s|%d|%v|%s",
			rep.Freq, rep.Every, rep.Weekdays, rep.Until)
		groups[key] = append(groups[key], r.id)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, ids := range groups {
		sid := seriesFromID(minTaskID(ids)) // 用组里最早的 ID 命名，肉眼可追溯
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE tasks SET series_id = ? WHERE id = ?`, sid, id); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO meta(k, v) VALUES('series_backfill', '2')
		ON CONFLICT(k) DO UPDATE SET v = excluded.v`); err != nil {
		return err
	}
	return tx.Commit()
}

// minTaskID 取 t 前缀数字最小的那个；解析不了就退回字典序
func minTaskID(ids []string) string {
	numOf := func(s string) (int, bool) {
		n, err := strconv.Atoi(strings.TrimPrefix(s, "t"))
		return n, err == nil
	}
	best := ids[0]
	for _, id := range ids[1:] {
		a, okA := numOf(best)
		b, okB := numOf(id)
		if okA && okB {
			if b < a {
				best = id
			}
		} else if id < best {
			best = id
		}
	}
	return best
}

// seriesFromID t105 -> s105，保持可读、与任务号对应
func seriesFromID(id string) string {
	return "s" + strings.TrimPrefix(id, "t")
}

/* ---------- 落地清洗 ---------- */

// sanitizeVer 清洗规则的版本号。改了 sanitizeAll 的校验逻辑就要 +1，
// 这样下次启动会重新全表扫一遍；平时重启直接跳过，不在 TF 卡上做无意义的全表读。
const sanitizeVer = "1"

// sanitizeAll 把库里已有的脏数据修干净。
//
// 写接口已经校验过入参，但数据还有别的入口：恢复上传的库、手工拷进来的库、老版本留下的记录。
// 这些值会直接进前端 innerHTML（due_time、颜色），只守"入口"是不够的，必须在落地侧再洗一遍。
// 幂等：meta.sanitize_ver 记录已跑过的版本，版本一致则跳过，避免每次启动都全表扫。
func (s *Store) sanitizeAll() error {
	var done string
	if s.db.QueryRow(`SELECT v FROM meta WHERE k = 'sanitize_ver'`).Scan(&done) == nil && done == sanitizeVer {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type projFix struct{ id, color string }
	var projFixes []projFix
	prows, err := tx.Query(`SELECT id, color FROM projects`)
	if err != nil {
		return err
	}
	for prows.Next() {
		var id, color string
		if err := prows.Scan(&id, &color); err != nil {
			prows.Close()
			return err
		}
		if c := sanitizeColor(color); c != color {
			projFixes = append(projFixes, projFix{id, c})
		}
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return err
	}
	for _, p := range projFixes {
		if _, err := tx.Exec(`UPDATE projects SET color = ? WHERE id = ?`, p.color, p.id); err != nil {
			return err
		}
	}

	type taskFix struct {
		id, status, priority, due, dueTime, rule, created, done string
	}
	var taskFixes []taskFix
	rows, err := tx.Query(`SELECT id, status, priority, due, due_time, repeat_rule, created_at, done_at FROM tasks`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f taskFix
		if err := rows.Scan(&f.id, &f.status, &f.priority, &f.due, &f.dueTime, &f.rule, &f.created, &f.done); err != nil {
			rows.Close()
			return err
		}
		status := f.status
		switch status {
		case "todo", "doing", "paused", "done":
		default:
			status = "todo"
		}
		priority := f.priority
		switch priority {
		case "high", "mid", "low":
		default:
			priority = "mid"
		}
		due, dueTime, created := f.due, f.dueTime, f.created
		if !validDate(due) {
			due = ""
		}
		if !validTime(dueTime) {
			dueTime = ""
		}
		if !validDate(created) {
			created = ""
		}
		done := f.done
		if !validDate(done) {
			done = ""
		}
		if status == "done" && done == "" {
			done = today()
		}
		if status != "done" {
			done = ""
		}
		rule := f.rule
		var rep Repeat
		if rule != "" {
			json.Unmarshal([]byte(rule), &rep)
		}
		if b, e := json.Marshal(normalizeRepeat(rep)); e == nil {
			if rule == "" {
				rule = string(b)
			} else if string(b) != rule {
				rule = string(b)
			}
		}
		if status != f.status || priority != f.priority || due != f.due ||
			dueTime != f.dueTime || rule != f.rule || created != f.created || done != f.done {
			taskFixes = append(taskFixes, taskFix{f.id, status, priority, due, dueTime, rule, created, done})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, f := range taskFixes {
		if _, err := tx.Exec(`UPDATE tasks SET status = ?, priority = ?, due = ?, due_time = ?,
			repeat_rule = ?, created_at = ?, done_at = ? WHERE id = ?`,
			f.status, f.priority, f.due, f.dueTime, f.rule, f.created, f.done, f.id); err != nil {
			return err
		}
	}
	// 无论有没有改到数据，都记下本次版本，避免下次启动再全表扫
	if _, err := tx.Exec(`INSERT INTO meta(k, v) VALUES('sanitize_ver', ?)
		ON CONFLICT(k) DO UPDATE SET v = excluded.v`, sanitizeVer); err != nil {
		return err
	}
	return tx.Commit()
}

/* ---------- 读 ---------- */

type querier interface {
	Query(string, ...interface{}) (*sql.Rows, error)
	QueryRow(string, ...interface{}) *sql.Row
}

// taskCols 列顺序与 scanTasks 一一对应，改一处必须改两处
const taskCols = `id, project_id, title, descr, status, priority, due, due_time,
	repeat_rule, series_id, created_at, done_at, rolled, deleted_at`

func scanTasks(rows *sql.Rows) ([]Task, error) {
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		var t Task
		var rule string
		var rolled int
		if err := rows.Scan(&t.ID, &t.ProjectID, &t.Title, &t.Desc, &t.Status, &t.Priority,
			&t.Due, &t.DueTime, &rule, &t.SeriesID, &t.CreatedAt, &t.DoneAt, &rolled,
			&t.DeletedAt); err != nil {
			return nil, err
		}
		if rule != "" {
			json.Unmarshal([]byte(rule), &t.Repeat)
		}
		t.Repeat = normalizeRepeat(t.Repeat)
		t.Rolled = rolled != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

// scanProjects 列顺序：id, name, color, deleted_at
func scanProjects(rows *sql.Rows) ([]Project, error) {
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Color, &p.DeletedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) readState(q querier) (State, error) {
	st := State{Projects: []Project{}, Tasks: []Task{}, Trash: &Trash{}}

	// 活数据一律走 *_live 视图（见 viewStmts 的说明）
	rows, err := q.Query(`SELECT id, name, color, deleted_at FROM projects_live ORDER BY _rid`)
	if err != nil {
		return st, err
	}
	st.Projects, err = scanProjects(rows)
	if err != nil {
		return st, err
	}

	trows, err := q.Query(`SELECT ` + taskCols + ` FROM tasks_live ORDER BY _rid`)
	if err != nil {
		return st, err
	}
	st.Tasks, err = scanTasks(trows)
	if err != nil {
		return st, err
	}

	// 回收站：读裸表里 deleted_at 非空的那些
	prrows, err := q.Query(`SELECT id, name, color, deleted_at FROM projects
		WHERE deleted_at != '' ORDER BY deleted_at DESC, rowid`)
	if err != nil {
		return st, err
	}
	if st.Trash.Projects, err = scanProjects(prrows); err != nil {
		return st, err
	}

	trrows, err := q.Query(`SELECT ` + taskCols + ` FROM tasks
		WHERE deleted_at != '' ORDER BY deleted_at DESC, rowid`)
	if err != nil {
		return st, err
	}
	if st.Trash.Tasks, err = scanTasks(trrows); err != nil {
		return st, err
	}

	var seq string
	if e := q.QueryRow(`SELECT v FROM meta WHERE k = 'seq'`).Scan(&seq); e == nil {
		fmt.Sscanf(seq, "%d", &st.Seq)
	}
	if st.Seq < 100 {
		st.Seq = 100
	}

	// 配置项：读不到或格式不对就用默认值
	st.ArchiveDays = metaInt(q, "archive_days", 30, 0, 3650)
	st.WarnHours = metaInt(q, "warn_hours", 24, 1, 720)
	st.WarnDays = metaInt(q, "warn_days", 3, 1, 60)
	// 默认视图：list（任务页，看板/列表两种模式）/ calendar。
	// 1.2.0 起这项只认 list / calendar，旧库里的 board 视为非法，落到默认值。
	st.DefaultView = metaStr(q, "default_view", "list")
	if st.DefaultView != "list" && st.DefaultView != "calendar" {
		st.DefaultView = "list"
	}
	return st, nil
}

func metaInt(q querier, key string, def, min, max int) int {
	var raw string
	if err := q.QueryRow(`SELECT v FROM meta WHERE k = ?`, key).Scan(&raw); err != nil {
		return def
	}
	v := def
	if _, err := fmt.Sscanf(raw, "%d", &v); err != nil {
		return def
	}
	if v < min {
		v = min
	}
	if v > max {
		v = max
	}
	return v
}

func metaStr(q querier, key, def string) string {
	var raw string
	if err := q.QueryRow(`SELECT v FROM meta WHERE k = ?`, key).Scan(&raw); err != nil || raw == "" {
		return def
	}
	return raw
}

func (s *Store) snapshotLocked() (Snapshot, error) {
	st, err := s.readState(s.db)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{State: st}, nil
}

func (s *Store) Snapshot() Snapshot {
	snap, err := s.SnapshotErr()
	if err != nil {
		// 读失败也返回结构完整的数据，前端不至于崩
		return Snapshot{State: State{Projects: []Project{}, Tasks: []Task{}, Seq: 100}}
	}
	return snap
}

// SnapshotErr 与 Snapshot 相同，但把读错误暴露出来。
// 导出/备份这类"数据是唯一产物"的场景必须用它：读失败时宁可报错，
// 也不能给用户下载一个空库还以为是备份成功了。
func (s *Store) SnapshotErr() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

/* ---------- 写 ---------- */

func (s *Store) nextSeq(tx *sql.Tx) (int, error) {
	var v int
	var raw string
	err := tx.QueryRow(`SELECT v FROM meta WHERE k = 'seq'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		v = 100
	} else if err != nil {
		return 0, err
	} else if _, e := fmt.Sscanf(raw, "%d", &v); e != nil {
		v = 100
	}
	v++
	if _, err := tx.Exec(`INSERT INTO meta(k, v) VALUES('seq', ?)
		ON CONFLICT(k) DO UPDATE SET v = excluded.v`, fmt.Sprintf("%d", v)); err != nil {
		return 0, err
	}
	return v, nil
}

func (s *Store) AddProject(name, color string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if name == "" {
		return Snapshot{}, errors.New("项目名称不能为空")
	}
	color = sanitizeColor(color)

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	seq, err := s.nextSeq(tx)
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := tx.Exec(`INSERT INTO projects(id, name, color, created_at) VALUES(?,?,?,?)`,
		fmt.Sprintf("p%d", seq), name, color, today()); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

func (s *Store) UpdateProject(id, name, color string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if color != "" {
		color = sanitizeColor(color)
	}

	res, err := s.db.Exec(`UPDATE projects SET
		name = CASE WHEN ? = '' THEN name ELSE ? END,
		color = CASE WHEN ? = '' THEN color ELSE ? END
		WHERE id = ?`, name, name, color, color, id)
	if err != nil {
		return Snapshot{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Snapshot{}, errNotFound
	}
	return s.snapshotLocked()
}

func (s *Store) AddTask(in Task) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if in.Title == "" {
		return Snapshot{}, errors.New("任务标题不能为空")
	}
	normalizeTask(&in)
	if err := checkTaskFields(in); err != nil {
		return Snapshot{}, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	if !projectExists(tx, in.ProjectID) {
		return Snapshot{}, errors.New("项目不存在")
	}

	seq, err := s.nextSeq(tx)
	if err != nil {
		return Snapshot{}, err
	}
	in.ID = fmt.Sprintf("t%d", seq)
	in.CreatedAt = today()
	in.DoneAt = ""
	in.Rolled = false
	// 循环任务首次创建时开一个组；后续每次生成都复制同一个组号
	if in.Repeat.Freq != "none" && in.SeriesID == "" {
		in.SeriesID = seriesFromID(in.ID)
	}
	if in.Status == "done" {
		in.DoneAt = today()
	}
	if err := insertTask(tx, in); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

func insertTask(tx *sql.Tx, t Task) error {
	rule, err := json.Marshal(t.Repeat)
	if err != nil {
		return err
	}
	rolled := 0
	if t.Rolled {
		rolled = 1
	}
	_, err = tx.Exec(`INSERT INTO tasks(id, project_id, title, descr, status, priority, due, due_time,
		repeat_rule, series_id, created_at, done_at, rolled) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.ProjectID, t.Title, t.Desc, t.Status, t.Priority,
		t.Due, t.DueTime, string(rule), t.SeriesID, t.CreatedAt, t.DoneAt, rolled)
	return err
}

func (s *Store) loadTask(q querier, id string) (Task, error) {
	var t Task
	var rule string
	var rolled int
	// 只认活任务：回收站里的任务不可编辑（要改先恢复）
	err := q.QueryRow(`SELECT `+taskCols+` FROM tasks_live WHERE id = ?`, id).
		Scan(&t.ID, &t.ProjectID, &t.Title, &t.Desc, &t.Status, &t.Priority,
			&t.Due, &t.DueTime, &rule, &t.SeriesID, &t.CreatedAt, &t.DoneAt, &rolled,
			&t.DeletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return t, errNotFound
	}
	if err != nil {
		return t, err
	}
	if rule != "" {
		json.Unmarshal([]byte(rule), &t.Repeat)
	}
	t.Repeat = normalizeRepeat(t.Repeat)
	t.Rolled = rolled != 0
	return t, nil
}

func (s *Store) UpdateTask(id string, in Task) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	old, err := s.loadTask(tx, id)
	if err != nil {
		return Snapshot{}, err
	}

	t := old
	t.ProjectID = in.ProjectID
	t.Title = in.Title
	t.Desc = in.Desc
	t.Priority = in.Priority
	t.Due = in.Due
	t.DueTime = in.DueTime
	t.Repeat = normalizeRepeat(in.Repeat)
	t.Status = in.Status
	// 原本一次性的任务改成循环时，补一个组号
	if t.Repeat.Freq != "none" && t.SeriesID == "" {
		t.SeriesID = seriesFromID(t.ID)
	}
	normalizeTask(&t)
	if t.Title == "" {
		return Snapshot{}, errors.New("任务标题不能为空")
	}
	if err := checkTaskFields(t); err != nil {
		return Snapshot{}, err
	}
	// 只在"换了项目"时校验目标项目存在：历史上留下的孤儿任务（项目已被手工删掉）
	// 仍然能被编辑，不至于彻底锁死。
	if t.ProjectID != old.ProjectID && !projectExists(tx, t.ProjectID) {
		return Snapshot{}, errors.New("项目不存在")
	}

	if t.Status == "done" && old.Status != "done" {
		// 刚完成：优先用客户端带来的完成时间（手动修正场景），没给或非法才落今天
		if validDate(in.DoneAt) && in.DoneAt != "" {
			t.DoneAt = in.DoneAt
		} else {
			t.DoneAt = today()
		}
		if next, ok := nextTask(t); ok {
			seq, err := s.nextSeq(tx)
			if err != nil {
				return Snapshot{}, err
			}
			next.ID = fmt.Sprintf("t%d", seq)
			next.CreatedAt = today()
			t.Rolled = true // 防止取消勾选后再次完成造成重复生成

			if err := updateTaskRow(tx, t); err != nil {
				return Snapshot{}, err
			}
			if err := insertTask(tx, next); err != nil {
				return Snapshot{}, err
			}
			if err := tx.Commit(); err != nil {
				return Snapshot{}, err
			}

			snap, err := s.snapshotLocked()
			if err != nil {
				return Snapshot{}, err
			}
			snap.Spawned = &Spawn{Due: next.Due, DueTime: next.DueTime, Title: next.Title}
			return snap, nil
		}
	} else if t.Status == "done" {
		// 已经是 done 的任务，允许单独修正完成时间（手动改完成日）；
		// 客户端没给则保留原值，原值也为空（脏数据）时兜底今天，保证 done 必有 done_at
		if validDate(in.DoneAt) && in.DoneAt != "" {
			t.DoneAt = in.DoneAt
		} else if t.DoneAt == "" {
			t.DoneAt = today()
		}
	} else {
		t.DoneAt = ""
	}

	if err := updateTaskRow(tx, t); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

func updateTaskRow(tx *sql.Tx, t Task) error {
	rule, err := json.Marshal(t.Repeat)
	if err != nil {
		return err
	}
	rolled := 0
	if t.Rolled {
		rolled = 1
	}
	_, err = tx.Exec(`UPDATE tasks SET project_id = ?, title = ?, descr = ?, status = ?, priority = ?,
		due = ?, due_time = ?, repeat_rule = ?, series_id = ?, done_at = ?, rolled = ? WHERE id = ?`,
		t.ProjectID, t.Title, t.Desc, t.Status, t.Priority,
		t.Due, t.DueTime, string(rule), t.SeriesID, t.DoneAt, rolled, t.ID)
	return err
}

// SetSettings 局部更新配置；字段为 nil 表示保持原值
func (s *Store) SetSettings(in Settings) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	set := func(k, v string) error {
		_, e := tx.Exec(`INSERT INTO meta(k, v) VALUES(?, ?)
			ON CONFLICT(k) DO UPDATE SET v = excluded.v`, k, v)
		return e
	}

	if in.ArchiveDays != nil {
		if *in.ArchiveDays < 0 || *in.ArchiveDays > 3650 {
			return Snapshot{}, errors.New("归档天数需在 0–3650 之间（0 表示不自动归档）")
		}
		if err := set("archive_days", fmt.Sprintf("%d", *in.ArchiveDays)); err != nil {
			return Snapshot{}, err
		}
	}
	if in.WarnHours != nil {
		if *in.WarnHours < 1 || *in.WarnHours > 720 {
			return Snapshot{}, errors.New("临近小时数需在 1–720 之间")
		}
		if err := set("warn_hours", fmt.Sprintf("%d", *in.WarnHours)); err != nil {
			return Snapshot{}, err
		}
	}
	if in.WarnDays != nil {
		if *in.WarnDays < 1 || *in.WarnDays > 60 {
			return Snapshot{}, errors.New("临近天数需在 1–60 之间")
		}
		if err := set("warn_days", fmt.Sprintf("%d", *in.WarnDays)); err != nil {
			return Snapshot{}, err
		}
	}
	if in.DefaultView != nil {
		v := *in.DefaultView
		if v != "list" && v != "calendar" {
			return Snapshot{}, errors.New("默认视图只能是 list 或 calendar")
		}
		if err := set("default_view", v); err != nil {
			return Snapshot{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

/* ---------- 删除 / 回收站 ----------
 *
 * 删除是"软删"：只把 deleted_at 写成当天，行还在库里，可在回收站恢复。
 * 只有 EmptyTrash / Purge* 才是真 DELETE。读路径全部走 *_live 视图，
 * 所以软删的数据不会漏进看板、日历、统计、导出。
 */

// DeleteTask 把任务放进回收站
func (s *Store) DeleteTask(id string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.db.Exec(`UPDATE tasks SET deleted_at = ?
		WHERE id = ? AND deleted_at = ''`, today(), id)
	if err != nil {
		return Snapshot{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Snapshot{}, errNotFound
	}
	return s.snapshotLocked()
}

// DeleteSeries 把同一循环组的所有历次记录（活着的那些）放进回收站。
// series 为空时返回参数错误，免得前端传错把一次性任务误删。
func (s *Store) DeleteSeries(series string) (Snapshot, error) {
	if series == "" {
		return Snapshot{}, errors.New("缺少组 ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.db.Exec(`UPDATE tasks SET deleted_at = ?
		WHERE series_id = ? AND deleted_at = ''`, today(), series)
	if err != nil {
		return Snapshot{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Snapshot{}, errNotFound
	}
	return s.snapshotLocked()
}

// DeleteProject 删项目，并把它下面的任务一起放进回收站（级联）。
// 恢复时按 project_id 关联，不需要额外记录"哪些任务是跟着项目删的"。
func (s *Store) DeleteProject(id string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	now := today()
	res, err := tx.Exec(`UPDATE projects SET deleted_at = ?
		WHERE id = ? AND deleted_at = ''`, now, id)
	if err != nil {
		return Snapshot{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Snapshot{}, errNotFound
	}
	if _, err := tx.Exec(`UPDATE tasks SET deleted_at = ?
		WHERE project_id = ? AND deleted_at = ''`, now, id); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

// RestoreTask 把任务从回收站恢复。若它所属项目也被删了，一并恢复——
// 否则会出现"侧栏没有这个项目、但在全部项目下能看见"的孤儿任务。
func (s *Store) RestoreTask(id string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	var pid string
	err = tx.QueryRow(`SELECT project_id FROM tasks
		WHERE id = ? AND deleted_at != ''`, id).Scan(&pid)
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, errNotFound
	}
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := tx.Exec(`UPDATE projects SET deleted_at = ''
		WHERE id = ? AND deleted_at != ''`, pid); err != nil {
		return Snapshot{}, err
	}
	if _, err := tx.Exec(`UPDATE tasks SET deleted_at = '' WHERE id = ?`, id); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

// RestoreProject 恢复项目，并把它下面所有被一起删掉的任务一并恢复
func (s *Store) RestoreProject(id string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE projects SET deleted_at = ''
		WHERE id = ? AND deleted_at != ''`, id)
	if err != nil {
		return Snapshot{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Snapshot{}, errNotFound
	}
	if _, err := tx.Exec(`UPDATE tasks SET deleted_at = ''
		WHERE project_id = ? AND deleted_at != ''`, id); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

// PurgeTask 从回收站里彻底删掉一条任务
func (s *Store) PurgeTask(id string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.db.Exec(`DELETE FROM tasks WHERE id = ? AND deleted_at != ''`, id)
	if err != nil {
		return Snapshot{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Snapshot{}, errNotFound
	}
	return s.snapshotLocked()
}

// PurgeProject 从回收站里彻底删掉项目和它下面的任务
func (s *Store) PurgeProject(id string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	// 只允许清理"已在回收站"的项目，避免把活项目一刀删掉
	var one int
	err = tx.QueryRow(`SELECT 1 FROM projects
		WHERE id = ? AND deleted_at != ''`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, errNotFound
	}
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := tx.Exec(`DELETE FROM tasks WHERE project_id = ?`, id); err != nil {
		return Snapshot{}, err
	}
	if _, err := tx.Exec(`DELETE FROM projects WHERE id = ?`, id); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

// EmptyTrash 清空回收站：真删除，不可恢复。
// 不顺手 VACUUM——那会整库重写一遍，在 TF 卡上是笔不必要的写；空间会被后续写入复用。
func (s *Store) EmptyTrash() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM tasks WHERE deleted_at != ''`); err != nil {
		return Snapshot{}, err
	}
	if _, err := tx.Exec(`DELETE FROM projects WHERE deleted_at != ''`); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotLocked()
}

/* ---------- 数据库备份与恢复 ---------- */

// BackupTo 用 VACUUM INTO 导出一份干净快照（已合并 WAL，可直接拷走）
func (s *Store) BackupTo(w io.Writer) error {
	s.mu.Lock()
	f, err := os.CreateTemp("", "gokancal-backup-*.db")
	if err != nil {
		s.mu.Unlock()
		return err
	}
	name := f.Name()
	f.Close()
	os.Remove(name) // VACUUM INTO 要求目标文件不存在

	esc := strings.ReplaceAll(filepath.ToSlash(name), "'", "''")
	_, err = s.db.Exec(`VACUUM INTO '` + esc + `'`)
	s.mu.Unlock()
	if err != nil {
		os.Remove(name)
		return fmt.Errorf("导出数据库失败: %w", err)
	}
	defer os.Remove(name)

	rf, err := os.Open(name)
	if err != nil {
		return err
	}
	defer rf.Close()
	if _, err := io.Copy(w, rf); err != nil {
		return err
	}
	return nil
}

// RestoreFrom 用上传的数据库整库替换。校验通过才落盘，
// 失败时旧库保持可用（不会被半截文件顶掉）。
func (s *Store) RestoreFrom(r io.Reader) (Snapshot, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxRestoreBytes+1))
	if err != nil {
		return Snapshot{}, err
	}
	if len(data) == 0 {
		return Snapshot{}, errors.New("上传内容为空")
	}
	if len(data) > maxRestoreBytes {
		return Snapshot{}, fmt.Errorf("文件超过 %d MB 上限", maxRestoreBytes>>20)
	}
	if len(data) < 512 || string(data[:16]) != "SQLite format 3\x00" {
		return Snapshot{}, errors.New("不是有效的 SQLite 数据库文件")
	}

	// 临时文件用唯一名、且整段在锁内完成。
	// 固定名 + 锁外写的话，两个并发恢复会互相截断对方的待恢复文件，可能恢复成错库。
	tmpFile, err := os.CreateTemp(filepath.Dir(s.path), ".restore-*.tmp")
	if err != nil {
		return Snapshot{}, fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmp := tmpFile.Name()
	tmpFile.Close()
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		os.Remove(tmp)
		return Snapshot{}, fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := validateDB(tmp); err != nil {
		os.Remove(tmp)
		return Snapshot{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// 留一份"换库前"的副本：换过去如果打不开或迁移失败，用它回滚，
	// 否则 s.db 会停在已关闭状态，整个服务只能重启。
	// 复制前先 checkpoint，否则 WAL 里已提交的数据不在主文件上，副本会缺数据。
	s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	prev := s.path + ".pre-restore"
	os.Remove(prev)
	if err := copyFile(s.path, prev); err != nil {
		os.Remove(tmp)
		return Snapshot{}, fmt.Errorf("备份当前库失败: %w", err)
	}
	// 回滚失败必须让调用方知道，不能假装成功
	rollback := func(cause error) error {
		os.Remove(s.path)
		os.Remove(s.path + "-wal")
		os.Remove(s.path + "-shm")
		if err := os.Rename(prev, s.path); err != nil {
			return fmt.Errorf("%w；且回滚失败（%v），原库留在 %s，请手工还原", cause, err, prev)
		}
		db, err := openDB(s.path)
		if err != nil {
			return fmt.Errorf("%w；且回滚后重新打开失败（%v），原库在 %s", cause, err, s.path)
		}
		s.db = db
		return cause
	}

	// 换库前先关掉旧连接，WAL/SHM 一并清掉，否则新库会读到旧的日志
	if err := s.db.Close(); err != nil {
		os.Remove(tmp)
		os.Remove(prev)
		return Snapshot{}, err
	}
	os.Remove(s.path + "-wal")
	os.Remove(s.path + "-shm")
	if err := os.Rename(tmp, s.path); err != nil {
		os.Remove(tmp)
		return Snapshot{}, rollback(fmt.Errorf("替换数据库失败: %w", err))
	}

	db, err := openDB(s.path)
	if err != nil {
		return Snapshot{}, rollback(fmt.Errorf("重新打开数据库失败: %w", err))
	}
	s.db = db
	if err := s.migrate(); err != nil {
		s.db.Close()
		return Snapshot{}, rollback(fmt.Errorf("迁移恢复的数据库失败: %w", err))
	}
	os.Remove(prev)
	return s.snapshotLocked()
}

// copyFile 整文件复制，恢复前的兜底备份用
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// validateDB 只读打开，确认是能用的待办库（必要的表都在）
func validateDB(path string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		return errors.New("数据库打不开：" + err.Error())
	}
	for _, tbl := range []string{"projects", "tasks"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
			WHERE type = 'table' AND name = ?`, tbl).Scan(&n); err != nil || n == 0 {
			return fmt.Errorf("缺少 %s 表，不是本系统的数据库", tbl)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&n); err != nil {
		return errors.New("读取 tasks 表失败：" + err.Error())
	}
	return nil
}

/* ---------- 规则与模型归一化 ---------- */

func normalizeRepeat(r Repeat) Repeat {
	switch r.Freq {
	case "daily", "weekly", "monthly", "yearly":
	default:
		r.Freq = "none"
	}
	// 上下限都要有：只设下限时 API 可以写进 every=100000，推算出来的日期毫无意义
	if r.Every < 1 {
		r.Every = 1
	}
	if r.Every > 365 {
		r.Every = 365
	}
	// 周几只收 1–7，去重并按周内顺序排好。
	// 不过滤的话 [0] / [8] 会让推算落到"随便哪天"（实测 [0] 会排到 8 天后）。
	clean := make([]int, 0, len(r.Weekdays))
	seen := [8]bool{}
	for _, d := range r.Weekdays {
		if d >= 1 && d <= 7 && !seen[d] {
			seen[d] = true
			clean = append(clean, d)
		}
	}
	sortInts(clean)
	r.Weekdays = clean
	// 结束日期按 YYYY-MM-DD 存，字符串比较即日期比较；格式不对就当没填
	if r.Until != "" {
		if _, err := time.ParseInLocation(dateLayout, r.Until, time.Local); err != nil {
			r.Until = ""
		}
	}
	return r
}

// sortInts 只有 1–7 个元素，插入排序足够，省得为此引入 sort
func sortInts(a []int) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

func normalizeTask(t *Task) {
	switch t.Status {
	case "todo", "doing", "paused", "done":
	default:
		t.Status = "todo"
	}
	switch t.Priority {
	case "high", "mid", "low":
	default:
		t.Priority = "mid"
	}
	t.Repeat = normalizeRepeat(t.Repeat)
}

// 日期与时间只允许固定格式。它们会原样拼进前端 HTML（卡片脚注、日历 chip），
// 一旦允许任意字符串就等于开了一条存储型 XSS 的路子，所以入口处必须拦死。
func validDate(v string) bool {
	if v == "" {
		return true
	}
	if len(v) != len(dateLayout) {
		return false
	}
	_, err := time.ParseInLocation(dateLayout, v, time.Local)
	return err == nil
}

func validTime(v string) bool {
	if v == "" {
		return true
	}
	if len(v) != 5 || v[2] != ':' {
		return false
	}
	_, err := time.Parse("15:04", v)
	return err == nil
}

// 颜色只接受 #RGB / #RRGGBB / #RRGGBBAA；非法值退回默认灰，避免污染 style 属性
func sanitizeColor(v string) string {
	if v == "" {
		return "#8A8A83"
	}
	if v[0] != '#' || (len(v) != 4 && len(v) != 7 && len(v) != 9) {
		return "#8A8A83"
	}
	for _, c := range v[1:] {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return "#8A8A83"
		}
	}
	return v
}

func checkTaskFields(t Task) error {
	if !validDate(t.Due) {
		return errors.New("截止日期格式必须是 YYYY-MM-DD")
	}
	if !validTime(t.DueTime) {
		return errors.New("截止时间格式必须是 HH:MM")
	}
	return nil
}

func projectExists(q querier, id string) bool {
	var one int
	return q.QueryRow(`SELECT 1 FROM projects_live WHERE id = ?`, id).Scan(&one) == nil
}

// nextTask 完成一个循环任务后生成下一张卡；不循环或已滚动过则返回 false
func nextTask(t Task) (Task, bool) {
	if t.Repeat.Freq == "none" || t.Repeat.Freq == "" || t.Rolled {
		return Task{}, false
	}
	next := t
	next.Status = "todo"
	next.DoneAt = ""
	next.Rolled = false
	next.Due = nextOccurrence(t.Due, t.Repeat)
	// 超过结束日期就不再排下一次
	if t.Repeat.Until != "" && next.Due > t.Repeat.Until {
		return Task{}, false
	}
	return next, true
}

/* ---------- 循环推算 ---------- */

func isoWeekday(t time.Time) int { return int(t.Weekday()+6)%7 + 1 }

func addMonthsClamped(anchor, from time.Time, n int) time.Time {
	total := int(from.Month()) - 1 + n
	y := from.Year() + total/12
	m := total % 12
	if m < 0 {
		m += 12
		y--
	}
	// 目标月 = 从 0 起的 m，对应日历月份 Month(m)+1；
	// 它的最后一天是「下个月的第 0 天」= Month(m)+2 的 0 号。
	// 原来写成 Month(m)+1 的 0 号，取到的是**上个月**的最后一天：
	// 1/31 遇 2 月不夹取（溢出成 3/3），3 月又被 2 月的 28 号误夹。
	last := time.Date(y, time.Month(m)+2, 0, 0, 0, 0, 0, time.Local).Day()
	day := anchor.Day()
	if day > last {
		day = last
	}
	return time.Date(y, time.Month(m)+1, day, 0, 0, 0, 0, time.Local)
}

// daysBetween 只按"日历天"算差，用 UTC 正午做基准避开夏令时造成的 23/25 小时
func daysBetween(a, b time.Time) int {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	ua := time.Date(ay, am, ad, 12, 0, 0, 0, time.UTC)
	ub := time.Date(by, bm, bd, 12, 0, 0, 0, time.UTC)
	return int(ub.Sub(ua) / (24 * time.Hour))
}

// nextOccurrence 从起始日按"周期"往后推，推到严格晚于今天为止。
//
// 关键约束：**必须保留相位**。起始日 12-01、每 7 天，今天 12-09，下一次是 12-15，
// 不是"今天 +7"。前端 stepOccur 的日历预排也是这个语义，两边必须一致（AGENTS §10.1）。
func nextOccurrence(due string, r Repeat) string {
	now := time.Now()
	todayT := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)

	anchor := todayT
	if due != "" {
		if d, err := time.ParseInLocation(dateLayout, due, time.Local); err == nil {
			anchor = d
		}
	}
	every := r.Every
	if every < 1 {
		every = 1
	}

	switch r.Freq {
	case "daily":
		cur := anchor
		if d := daysBetween(anchor, todayT); d > 0 {
			// 已经逾期：按整周期跳到今天之后的那一格，保住相位
			cur = anchor.AddDate(0, 0, (d/every+1)*every)
		} else {
			cur = anchor.AddDate(0, 0, every)
		}
		return cur.Format(dateLayout)

	case "weekly":
		wd := r.Weekdays
		if len(wd) == 0 {
			wd = []int{isoWeekday(anchor)}
		}
		if len(wd) > 1 {
			// 多周几：忽略 every，按周内轮转（与前端 stepOccur 一致）
			nextWd := func(t time.Time) time.Time {
				for i := 0; i < 7; i++ {
					t = t.AddDate(0, 0, 1)
					if containsInt(wd, isoWeekday(t)) {
						return t
					}
				}
				return t
			}
			cur := nextWd(anchor)
			for i := 0; !cur.After(todayT) && i < 4000; i++ {
				cur = nextWd(cur)
			}
			return cur.Format(dateLayout)
		}
		target := wd[0]
		cur := anchor
		for i := 0; i < 7 && isoWeekday(cur) != target; i++ {
			cur = cur.AddDate(0, 0, 1)
		}
		if !cur.After(anchor) {
			cur = cur.AddDate(0, 0, 7*every)
		}
		for i := 0; !cur.After(todayT) && i < 4000; i++ {
			cur = cur.AddDate(0, 0, 7*every)
		}
		return cur.Format(dateLayout)

	case "monthly":
		return advanceMonths(anchor, todayT, every).Format(dateLayout)

	case "yearly":
		return advanceMonths(anchor, todayT, 12*every).Format(dateLayout)
	}
	return due
}

// advanceMonths 按月推进到严格晚于 today，先按月差整跳，避免"推 240 次还停在 1920 年"
func advanceMonths(anchor, todayT time.Time, step int) time.Time {
	if step < 1 {
		step = 1
	}
	// 至少要推进一格：起始日在未来时，下一次是 anchor+step，不是 anchor 本身
	cur := addMonthsClamped(anchor, anchor, step)
	if !cur.After(todayT) {
		if months := (todayT.Year()-cur.Year())*12 + int(todayT.Month()-cur.Month()); months > 0 {
			if k := months / step; k > 0 {
				cur = addMonthsClamped(anchor, cur, k*step)
			}
		}
		for i := 0; i < 4 && !cur.After(todayT); i++ {
			cur = addMonthsClamped(anchor, cur, step)
		}
	}
	return cur
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// 不再播种示例数据：新库打开就是空白看板，用户自己建项目。
// 早期为了"首次打开有演示"灌 17 条示例任务，反而让用户误以为打包里塞了 demo。
