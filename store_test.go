package main

import (
	"path/filepath"
	"testing"
	"time"
)

// 这些用例只覆盖纯函数：日期推算、规则归一化、字段校验。
// 改循环规则前先跑一遍，两份实现（服务端 nextOccurrence / 前端 stepOccur）的语义都在这里钉着。

func d(offset int) string {
	return time.Now().AddDate(0, 0, offset).Format(dateLayout)
}

func mustDate(t *testing.T, v string) time.Time {
	t.Helper()
	d, err := time.ParseInLocation(dateLayout, v, time.Local)
	if err != nil {
		t.Fatalf("日期解析失败 %q: %v", v, err)
	}
	return d
}

func TestNormalizeRepeat(t *testing.T) {
	cases := []struct {
		name string
		in   Repeat
		want Repeat
	}{
		{"非法周几被过滤并去重排序", Repeat{Freq: "weekly", Every: 1, Weekdays: []int{3, 0, 8, 3, 1}},
			Repeat{Freq: "weekly", Every: 1, Weekdays: []int{1, 3}}},
		{"every 下限", Repeat{Freq: "daily", Every: 0, Weekdays: []int{}}, Repeat{Freq: "daily", Every: 1, Weekdays: []int{}}},
		{"every 上限", Repeat{Freq: "daily", Every: 9999, Weekdays: []int{}}, Repeat{Freq: "daily", Every: 365, Weekdays: []int{}}},
		{"非法 freq 归零", Repeat{Freq: "hourly", Every: 1, Weekdays: []int{}}, Repeat{Freq: "none", Every: 1, Weekdays: []int{}}},
		{"非法 until 清空", Repeat{Freq: "daily", Every: 1, Weekdays: []int{}, Until: "2026-13-45"},
			Repeat{Freq: "daily", Every: 1, Weekdays: []int{}}},
		{"合法 until 保留", Repeat{Freq: "daily", Every: 1, Weekdays: []int{}, Until: "2026-12-31"},
			Repeat{Freq: "daily", Every: 1, Weekdays: []int{}, Until: "2026-12-31"}},
	}
	for _, c := range cases {
		got := normalizeRepeat(c.in)
		if got.Freq != c.want.Freq || got.Every != c.want.Every || got.Until != c.want.Until {
			t.Errorf("%s: got %+v want %+v", c.name, got, c.want)
		}
		if len(got.Weekdays) != len(c.want.Weekdays) {
			t.Errorf("%s: weekdays got %v want %v", c.name, got.Weekdays, c.want.Weekdays)
			continue
		}
		for i := range got.Weekdays {
			if got.Weekdays[i] != c.want.Weekdays[i] {
				t.Errorf("%s: weekdays got %v want %v", c.name, got.Weekdays, c.want.Weekdays)
				break
			}
		}
		if got.Weekdays == nil {
			t.Errorf("%s: weekdays 不能是 nil（序列化成 null）", c.name)
		}
	}
}

func TestNextOccurrenceDaily(t *testing.T) {
	// 每 1 天、到期日就是今天 → 排到明天
	if got, want := nextOccurrence(d(0), Repeat{Freq: "daily", Every: 1}), d(1); got != want {
		t.Errorf("每日: got %s want %s", got, want)
	}
	// 逾期 8 天、每 7 天 → 必须保住相位：anchor+14，而不是"今天+7"
	anchor := d(-8)
	got := mustDate(t, nextOccurrence(anchor, Repeat{Freq: "daily", Every: 7}))
	want := mustDate(t, anchor).AddDate(0, 0, 14)
	if !got.Equal(want) {
		t.Errorf("每 7 天逾期: got %s want %s", got.Format(dateLayout), want.Format(dateLayout))
	}
}

func TestNextOccurrenceWeekly(t *testing.T) {
	// 单周几、起始日不在该周几：下一次就是"之后的第一个该周几"
	anchor := d(-3)
	target := isoWeekday(mustDate(t, anchor).AddDate(0, 0, 1))
	got := mustDate(t, nextOccurrence(anchor, Repeat{Freq: "weekly", Every: 1, Weekdays: []int{target}}))
	if isoWeekday(got) != target {
		t.Errorf("周几不对: got %s (周%d) want 周%d", got.Format(dateLayout), isoWeekday(got), target)
	}
	if !got.After(mustDate(t, anchor)) {
		t.Errorf("必须晚于起始日: got %s anchor %s", got.Format(dateLayout), anchor)
	}

	// 起始日正好是目标周几、每 2 周 → 下一次是 +14 天（必须以今天为基准，否则会被"晚于今天"再推一格）
	base := d(0)
	wd := isoWeekday(mustDate(t, base))
	got = mustDate(t, nextOccurrence(base, Repeat{Freq: "weekly", Every: 2, Weekdays: []int{wd}}))
	if want := mustDate(t, base).AddDate(0, 0, 14); !got.Equal(want) {
		t.Errorf("每 2 周: got %s want %s", got.Format(dateLayout), want.Format(dateLayout))
	}

	// 多周几：结果必须落在集合里且晚于今天
	got = mustDate(t, nextOccurrence(d(-30), Repeat{Freq: "weekly", Every: 1, Weekdays: []int{1, 3, 5}}))
	if !containsInt([]int{1, 3, 5}, isoWeekday(got)) {
		t.Errorf("多周几落到周%d，不在集合内", isoWeekday(got))
	}
	if !got.After(mustDate(t, d(0))) {
		t.Errorf("多周几必须晚于今天: got %s", got.Format(dateLayout))
	}
}

func TestNextOccurrenceMonthlyClamp(t *testing.T) {
	// 1/31 + 1 月 → 2 月最后一天，不溢出到 3 月（旧实现取错"上个月最后一天"，会得到 3/3）
	jan := time.Date(2026, 1, 31, 0, 0, 0, 0, time.Local)
	feb := addMonthsClamped(jan, jan, 1)
	if feb.Month() != time.February || feb.Day() != 28 {
		t.Fatalf("月末夹取失败: %s（期望 2026-02-28）", feb.Format(dateLayout))
	}
	// 3/31 + 1 月 → 4/30，不能变成 5/1
	mar := time.Date(2026, 3, 31, 0, 0, 0, 0, time.Local)
	apr := addMonthsClamped(mar, mar, 1)
	if apr.Month() != time.April || apr.Day() != 30 {
		t.Fatalf("30 天月份夹取失败: %s（期望 2026-04-30）", apr.Format(dateLayout))
	}
	// 距今一百多年的月度任务，必须推到今天之后（旧实现只推 240 次，停在 1934 年）
	got := mustDate(t, nextOccurrence("1900-01-31", Repeat{Freq: "monthly", Every: 1}))
	if !got.After(mustDate(t, d(0))) {
		t.Errorf("久远月度任务仍排在过去: %s", got.Format(dateLayout))
	}

	// 起始日在未来：下一次是"再推一个周期"，不能把起始日本身返回
	fut := time.Now().AddDate(0, 2, 0)
	fut = time.Date(fut.Year(), fut.Month(), 28, 0, 0, 0, 0, time.Local)
	got = mustDate(t, nextOccurrence(fut.Format(dateLayout), Repeat{Freq: "monthly", Every: 1}))
	if want := addMonthsClamped(fut, fut, 1); !got.Equal(want) {
		t.Errorf("未来起始日: got %s want %s", got.Format(dateLayout), want.Format(dateLayout))
	}
}

func TestNextOccurrenceYearly(t *testing.T) {
	got := mustDate(t, nextOccurrence("2000-02-29", Repeat{Freq: "yearly", Every: 1}))
	if !got.After(mustDate(t, d(0))) {
		t.Errorf("年度任务必须晚于今天: %s", got.Format(dateLayout))
	}
	if got.Month() != time.February || got.Day() != 28 {
		t.Errorf("2/29 在平年应夹到 2/28，got %s", got.Format(dateLayout))
	}
}

func TestNextTaskRespectsUntilAndRolled(t *testing.T) {
	base := Task{ID: "t1", Due: d(0), Repeat: Repeat{Freq: "daily", Every: 1, Weekdays: []int{}}, Status: "done"}
	if _, ok := nextTask(base); !ok {
		t.Fatal("普通循环任务应生成下一次")
	}
	rolled := base
	rolled.Rolled = true
	if _, ok := nextTask(rolled); ok {
		t.Error("rolled=1 时不得再生成，这是防重复的唯一保险")
	}
	until := base
	until.Repeat.Until = d(0)
	if _, ok := nextTask(until); ok {
		t.Error("until 已过/等于当日时不应再生成")
	}
	none := base
	none.Repeat = Repeat{Freq: "none", Every: 1, Weekdays: []int{}}
	if _, ok := nextTask(none); ok {
		t.Error("一次性任务不应生成")
	}
}

func TestFieldValidation(t *testing.T) {
	if !validDate("2026-12-09") || !validDate("") {
		t.Error("合法日期被判非法")
	}
	for _, bad := range []string{"2026-13-01", "not-a-date", "<img src=x>", "2026-1-9"} {
		if validDate(bad) {
			t.Errorf("%q 应被判非法", bad)
		}
	}
	if !validTime("09:00") || !validTime("") {
		t.Error("合法时间被判非法")
	}
	for _, bad := range []string{"9:00", "24:00", "09:60", `<img src=x onerror=alert(1)>`} {
		if validTime(bad) {
			t.Errorf("%q 应被判非法", bad)
		}
	}
	if got := sanitizeColor(`#000" onmouseover="alert(1)`); got != "#8A8A83" {
		t.Errorf("恶意颜色未被拦下: %s", got)
	}
	if got := sanitizeColor("#1D9E75"); got != "#1D9E75" {
		t.Errorf("合法颜色被改写: %s", got)
	}
}

func TestDaysBetweenIgnoresDST(t *testing.T) {
	a := time.Date(2026, 3, 1, 0, 0, 0, 0, time.Local)
	b := time.Date(2026, 4, 1, 0, 0, 0, 0, time.Local)
	if got := daysBetween(a, b); got != 31 {
		t.Errorf("跨夏令时天数算错: got %d want 31", got)
	}
}

// 完成时间（done_at）语义：done 必有值 / 非 done 必为空 / 允许手动修正。
func TestDoneAtInvariant(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "doneat.db"))
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	defer st.Close()

	snap, err := st.AddProject("P", "#1D9E75")
	if err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	pid := snap.Projects[0].ID

	newTask := func(status string) Task {
		s, err := st.AddTask(Task{ProjectID: pid, Title: "T", Status: status, Priority: "mid"})
		if err != nil {
			t.Fatalf("建任务失败: %v", err)
		}
		for _, tk := range s.Tasks {
			if tk.Title == "T" {
				return tk
			}
		}
		t.Fatal("找不到刚建的任务")
		return Task{}
	}
	patch := func(tk Task, status, doneAt string) Task {
		in := tk
		in.Status = status
		in.DoneAt = doneAt
		s, err := st.UpdateTask(tk.ID, in)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		for _, x := range s.Tasks {
			if x.ID == tk.ID {
				return x
			}
		}
		t.Fatal("更新后找不到任务")
		return Task{}
	}

	// 1) 新建即完成：没给 doneAt → 落今天
	tk := newTask("done")
	if tk.DoneAt != today() {
		t.Errorf("新建完成未落今天: %q", tk.DoneAt)
	}

	// 2) 非 done 完成：done_at 必须被清空
	tk2 := newTask("todo")
	done := patch(tk2, "done", "")
	if done.DoneAt != today() {
		t.Errorf("标完成未落今天: %q", done.DoneAt)
	}
	undone := patch(done, "todo", "")
	if undone.DoneAt != "" {
		t.Errorf("取消完成后 done_at 未清空: %q", undone.DoneAt)
	}

	// 3) 手动修正完成时间（已完成后改历史日期）
	fixed := patch(done, "done", "2026-01-15")
	if fixed.DoneAt != "2026-01-15" {
		t.Errorf("手动改完成时间未生效: %q", fixed.DoneAt)
	}

	// 4) 非法 doneAt 必须被忽略（不能落库）
	bad := patch(fixed, "done", "not-a-date")
	if bad.DoneAt != "2026-01-15" {
		t.Errorf("非法 doneAt 应被忽略，保留原值: %q", bad.DoneAt)
	}
	if bad2 := patch(fixed, "done", `<img src=x>`); bad2.DoneAt != "2026-01-15" {
		t.Errorf("恶意 doneAt 写进去了: %q", bad2.DoneAt)
	}
}

/* ---------- 软删除与回收站 ---------- */

func trHasTask(list []Task, id string) bool {
	for _, x := range list {
		if x.ID == id {
			return true
		}
	}
	return false
}

func trHasProject(list []Project, id string) bool {
	for _, x := range list {
		if x.ID == id {
			return true
		}
	}
	return false
}

func TestSoftDeleteAndTrash(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "trash.db"))
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	defer st.Close()

	snap, err := st.AddProject("P", "#1D9E75")
	if err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	pid := snap.Projects[0].ID

	add := func(title, status string) string {
		s, err := st.AddTask(Task{ProjectID: pid, Title: title, Status: status, Priority: "mid"})
		if err != nil {
			t.Fatalf("建任务失败: %v", err)
		}
		for _, x := range s.Tasks {
			if x.Title == title {
				return x.ID
			}
		}
		t.Fatalf("找不到刚建的任务 %s", title)
		return ""
	}

	a := add("A", "todo")
	b := add("B", "done")

	// 1) 删任务：从活列表消失，进回收站，并带上删除日期
	s, err := st.DeleteTask(a)
	if err != nil {
		t.Fatalf("删任务失败: %v", err)
	}
	if trHasTask(s.Tasks, a) {
		t.Error("删除后任务仍在活列表里")
	}
	if s.Trash == nil || !trHasTask(s.Trash.Tasks, a) {
		t.Error("删除后任务没进回收站")
	}
	for _, x := range s.Trash.Tasks {
		if x.ID == a && x.DeletedAt == "" {
			t.Error("回收站里的任务缺少 deletedAt")
		}
	}

	// 2) 回收站里的任务不可编辑，也不能重复删
	if _, err := st.UpdateTask(a, Task{ProjectID: pid, Title: "改", Status: "todo", Priority: "mid"}); err == nil {
		t.Error("回收站里的任务不应可编辑")
	}
	if _, err := st.DeleteTask(a); err == nil {
		t.Error("重复删除应当报记录不存在")
	}

	// 3) 恢复任务
	s, err = st.RestoreTask(a)
	if err != nil {
		t.Fatalf("恢复任务失败: %v", err)
	}
	if !trHasTask(s.Tasks, a) {
		t.Error("恢复后任务没回到活列表")
	}
	if s.Trash != nil && trHasTask(s.Trash.Tasks, a) {
		t.Error("恢复后任务仍在回收站")
	}

	// 4) 删项目：项目与其下任务一起进回收站
	s, err = st.DeleteProject(pid)
	if err != nil {
		t.Fatalf("删项目失败: %v", err)
	}
	if len(s.Projects) != 0 {
		t.Errorf("删项目后活项目数应为 0，实为 %d", len(s.Projects))
	}
	if s.Trash == nil || !trHasProject(s.Trash.Projects, pid) {
		t.Error("删除的项目没进回收站")
	}
	if trHasTask(s.Tasks, a) || trHasTask(s.Tasks, b) {
		t.Error("项目下的任务没跟着进回收站")
	}
	if !trHasTask(s.Trash.Tasks, a) || !trHasTask(s.Trash.Tasks, b) {
		t.Error("项目下的任务没出现在回收站里")
	}

	// 5) 已删项目不能再往里建任务
	if _, err := st.AddTask(Task{ProjectID: pid, Title: "C", Status: "todo", Priority: "mid"}); err == nil {
		t.Error("已删项目不应还能建任务")
	}

	// 6) 恢复项目：项目与其任务一起回来
	s, err = st.RestoreProject(pid)
	if err != nil {
		t.Fatalf("恢复项目失败: %v", err)
	}
	if len(s.Projects) != 1 {
		t.Errorf("恢复后活项目数应为 1，实为 %d", len(s.Projects))
	}
	if !trHasTask(s.Tasks, a) || !trHasTask(s.Tasks, b) {
		t.Error("恢复项目后任务没一起回来")
	}

	// 7) 彻底删除单条
	if _, err := st.DeleteTask(a); err != nil {
		t.Fatalf("删任务失败: %v", err)
	}
	s, err = st.PurgeTask(a)
	if err != nil {
		t.Fatalf("彻底删除失败: %v", err)
	}
	if s.Trash != nil && trHasTask(s.Trash.Tasks, a) {
		t.Error("彻底删除后仍在回收站")
	}
	if _, err := st.RestoreTask(a); err == nil {
		t.Error("彻底删除后不应能恢复")
	}

	// 8) 清空回收站
	if _, err := st.DeleteProject(pid); err != nil {
		t.Fatalf("删项目失败: %v", err)
	}
	s, err = st.EmptyTrash()
	if err != nil {
		t.Fatalf("清空回收站失败: %v", err)
	}
	if s.Trash != nil && (len(s.Trash.Tasks) > 0 || len(s.Trash.Projects) > 0) {
		t.Error("清空后回收站仍有内容")
	}
	if _, err := st.RestoreProject(pid); err == nil {
		t.Error("清空后不应还能恢复项目")
	}
}

// DeleteSeries 应当只把"活着的"历次放进回收站，已删的不会重复计数
func TestDeleteSeriesSoft(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "series.db"))
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	defer st.Close()

	snap, err := st.AddProject("P", "#2F6FEB")
	if err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	pid := snap.Projects[0].ID
	due := d(1)

	s, err := st.AddTask(Task{
		ProjectID: pid, Title: "R", Status: "todo", Priority: "mid", Due: due,
		Repeat: Repeat{Freq: "weekly", Every: 1, Weekdays: []int{}},
	})
	if err != nil {
		t.Fatalf("建循环任务失败: %v", err)
	}
	first := s.Tasks[0]
	if first.SeriesID == "" {
		t.Fatal("循环任务应当有 seriesId")
	}

	// 完成一次 → 生成下一次，同属一组
	in := first
	in.Status = "done"
	s, err = st.UpdateTask(first.ID, in)
	if err != nil {
		t.Fatalf("完成失败: %v", err)
	}
	if len(s.Tasks) != 2 {
		t.Fatalf("完成后应有 2 条，实为 %d", len(s.Tasks))
	}

	// 删整串 → 两条都进回收站
	s, err = st.DeleteSeries(first.SeriesID)
	if err != nil {
		t.Fatalf("删整串失败: %v", err)
	}
	if len(s.Tasks) != 0 {
		t.Errorf("删整串后活任务应为 0，实为 %d", len(s.Tasks))
	}
	if s.Trash == nil || len(s.Trash.Tasks) != 2 {
		t.Errorf("回收站应有 2 条，实为 %d", len(s.Trash.Tasks))
	}

	// 再删一次同一串 → 已经没有活的了，应报不存在
	if _, err := st.DeleteSeries(first.SeriesID); err == nil {
		t.Error("重复删整串应当报记录不存在")
	}
}
