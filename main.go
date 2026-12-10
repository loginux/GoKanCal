package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web
var webFS embed.FS

// MCP 桥接的源码与文档跟着二进制一起走：agent 可以直接从设备上取到
// 与服务端同版本的 gokancal_mcp.py，不必去 GitHub 拉（那条路在内网常常不通）。
// 内嵌是原样字节：压缩只省 15KB（约 0.15%），却要引入「预压缩产物忘了重新生成」
// 这类静默失配，不划算。tar.gz 在运行时现压，不额外占二进制。
//
//go:embed mcp/gokancal_mcp.py
var mcpPy []byte

//go:embed mcp/README.md
var mcpDoc []byte

// 构建时通过 -ldflags "-X main.version=..." 注入
var (
	version = "dev"
	commit  = "none"
	buildAt = "unknown"
)

// startedAt 进程启动时刻，供 /api/version 上报运行时长
var startedAt = time.Now()

func main() {
	addr := flag.String("addr", ":8080", "HTTP 监听地址")
	dbPath := flag.String("db", "gokancal.db", "SQLite 数据库文件路径")
	showVer := flag.Bool("version", false, "打印版本信息后退出")
	flag.Parse()

	if *showVer {
		fmt.Printf("gokancal %s (%s, %s)\n", version, commit, buildAt)
		return
	}

	st, err := OpenStore(*dbPath)
	if err != nil {
		log.Fatalf("打开数据库失败：%v", err)
	}
	defer st.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/", st.api)
	mux.HandleFunc("/mcp/", mcpServe)

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("加载前端资源失败：%v", err)
	}
	mux.Handle("/", noStoreStatic(http.FileServer(http.FS(sub))))

	srv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		<-ch
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	log.Printf("GoKanCal %s 已启动：http://localhost%s", version, *addr)
	log.Printf("数据库：%s", absPath(*dbPath))
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
	log.Printf("已停止")
}

func absPath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, p)
	}
	return p
}

// noStoreStatic 前端单页不缓存，避免升级后浏览器拿到旧版本
func noStoreStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".html") || r.URL.Path == "/" {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

/* ---------- HTTP API ---------- */

func (s *Store) api(w http.ResponseWriter, r *http.Request) {
	p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
	parts := strings.Split(p, "/")

	switch {
	case len(parts) == 1 && parts[0] == "state" && r.Method == http.MethodGet:
		// 读失败必须报 500：返回空快照会让前端显示"已连接 + 空看板"，
		// 用户无法区分"库坏了"和"数据被删了"
		snap, err := s.SnapshotErr()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "读取数据失败："+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)

	case len(parts) == 1 && parts[0] == "version" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"version": version, "commit": commit, "buildAt": buildAt,
			"uptime": int64(time.Since(startedAt).Seconds()),
		})

	case len(parts) == 1 && parts[0] == "export" && r.Method == http.MethodGet:
		s.handleExport(w, r)

	case len(parts) == 1 && parts[0] == "backup" && r.Method == http.MethodGet:
		s.handleBackup(w, r)

	case len(parts) == 1 && parts[0] == "restore" && r.Method == http.MethodPost:
		s.handleRestore(w, r)

	case len(parts) == 2 && parts[0] == "series" && r.Method == http.MethodDelete:
		snap, err := s.DeleteSeries(parts[1])
		reply(w, snap, err)

	case len(parts) == 1 && parts[0] == "projects" && r.Method == http.MethodPost:
		var body struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		snap, err := s.AddProject(strings.TrimSpace(body.Name), body.Color)
		reply(w, snap, err)

	case len(parts) == 2 && parts[0] == "projects" && r.Method == http.MethodPut:
		var body struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		snap, err := s.UpdateProject(parts[1], strings.TrimSpace(body.Name), body.Color)
		reply(w, snap, err)

	case len(parts) == 2 && parts[0] == "projects" && r.Method == http.MethodDelete:
		// 软删：项目连同它的任务一起进回收站
		snap, err := s.DeleteProject(parts[1])
		reply(w, snap, err)

	case len(parts) >= 1 && parts[0] == "trash":
		s.handleTrash(w, r, parts)

	case len(parts) == 1 && parts[0] == "settings" && r.Method == http.MethodPut:
		var body Settings
		if !readJSON(w, r, &body) {
			return
		}
		snap, err := s.SetSettings(body)
		reply(w, snap, err)

	case len(parts) == 1 && parts[0] == "tasks" && r.Method == http.MethodPost:
		var t Task
		if !readJSON(w, r, &t) {
			return
		}
		t.Title = strings.TrimSpace(t.Title)
		snap, err := s.AddTask(t)
		reply(w, snap, err)

	case len(parts) == 2 && parts[0] == "tasks":
		switch r.Method {
		case http.MethodPut:
			var t Task
			if !readJSON(w, r, &t) {
				return
			}
			t.Title = strings.TrimSpace(t.Title)
			snap, err := s.UpdateTask(parts[1], t)
			reply(w, snap, err)
		case http.MethodDelete:
			snap, err := s.DeleteTask(parts[1])
			reply(w, snap, err)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "不支持的方法")
		}

	default:
		// 路径认得、方法不对 → 405；路径本身不认识 → 404。
		// 原来的写法把 POST /api/state 也报成 404，和 §5 的契约不一致。
		if len(parts) >= 1 && apiPaths[parts[0]] {
			writeErr(w, http.StatusMethodNotAllowed, "不支持的方法")
			return
		}
		writeErr(w, http.StatusNotFound, "接口不存在")
	}
}

// apiPaths 已知的一级路径，用来区分 405 与 404
var apiPaths = map[string]bool{
	"state": true, "version": true, "export": true, "backup": true,
	"restore": true, "projects": true, "tasks": true, "settings": true, "series": true,
	"trash": true,
}

// handleTrash 回收站操作：
//
//	POST   /api/trash/task/{id}     恢复任务
//	POST   /api/trash/project/{id}  恢复项目（连带恢复它下面被一起删的任务）
//	DELETE /api/trash/task/{id}     彻底删除任务
//	DELETE /api/trash/project/{id}  彻底删除项目及其任务
//	DELETE /api/trash               清空回收站
func (s *Store) handleTrash(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 1 {
		if r.Method != http.MethodDelete {
			writeErr(w, http.StatusMethodNotAllowed, "不支持的方法")
			return
		}
		snap, err := s.EmptyTrash()
		reply(w, snap, err)
		return
	}
	if len(parts) != 3 {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}

	kind, id := parts[1], parts[2]
	var (
		snap Snapshot
		err  error
	)
	switch {
	case kind == "task" && r.Method == http.MethodPost:
		snap, err = s.RestoreTask(id)
	case kind == "project" && r.Method == http.MethodPost:
		snap, err = s.RestoreProject(id)
	case kind == "task" && r.Method == http.MethodDelete:
		snap, err = s.PurgeTask(id)
	case kind == "project" && r.Method == http.MethodDelete:
		snap, err = s.PurgeProject(id)
	case kind == "task" || kind == "project":
		writeErr(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	default:
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	reply(w, snap, err)
}

func reply(w http.ResponseWriter, snap Snapshot, err error) {
	if err != nil {
		if err == errNotFound {
			writeErr(w, http.StatusNotFound, "记录不存在")
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v interface{}) bool {
	// 只收 application/json：这既是对客户端的约束，也顺手挡掉"跨站表单式"的简单请求
	// （text/plain / form-urlencoded 不触发 CORS 预检，不校验就等于给局域网开了个写接口）
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		writeErr(w, http.StatusUnsupportedMediaType, "请求需为 application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "请求内容解析失败："+err.Error())
		return false
	}
	return true
}

/* ---------- 数据导出 ---------- */

var (
	statusText = map[string]string{"todo": "待办", "doing": "进行中", "paused": "挂起", "done": "已完成"}
	prioText   = map[string]string{"high": "高", "mid": "中", "low": "低"}
	weekText   = []string{"一", "二", "三", "四", "五", "六", "日"}
)

// repeatText 把规则翻成能读的一句话，CSV 给人看用
func repeatText(r Repeat) string {
	if r.Freq == "" || r.Freq == "none" {
		return ""
	}
	unit := map[string]string{"daily": "天", "weekly": "周", "monthly": "月", "yearly": "年"}[r.Freq]
	every := r.Every
	if every < 1 {
		every = 1
	}
	s := fmt.Sprintf("每 %d %s", every, unit)
	if r.Freq == "weekly" && len(r.Weekdays) > 0 {
		names := make([]string, 0, len(r.Weekdays))
		for _, d := range r.Weekdays {
			if d >= 1 && d <= 7 {
				names = append(names, "周"+weekText[d-1])
			}
		}
		if len(names) > 0 {
			s += " " + strings.Join(names, "、")
		}
	}
	if r.Until != "" {
		s += " 至 " + r.Until
	}
	return s
}

// handleExport /api/export?format=json|csv，默认 json
func (s *Store) handleExport(w http.ResponseWriter, r *http.Request) {
	// 导出是"数据唯一产物"，读失败必须报错，不能导出一份空文件让用户以为备份成功
	snap, err := s.SnapshotErr()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取数据失败："+err.Error())
		return
	}
	stamp := time.Now().Format("20060102-1504")
	// 导出的是"活数据"：回收站里的东西不该混进来（整库备份走 /api/backup）
	snap.Trash = nil

	if strings.ToLower(r.URL.Query().Get("format")) != "csv" {
		body, err := json.MarshalIndent(snap.State, "", "  ")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "导出失败："+err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="gokancal-backup-`+stamp+`.json"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Write(body)
		return
	}

	buf := &bytes.Buffer{}
	buf.WriteString("\xEF\xBB\xBF") // BOM：Excel 直接打开中文不乱码
	cw := csv.NewWriter(buf)
	cw.Write([]string{"项目", "标题", "描述", "状态", "优先级", "截止日期", "截止时间",
		"重复", "完成日期", "创建日期", "归档"})

	projName := make(map[string]string, len(snap.Projects))
	for _, p := range snap.Projects {
		projName[p.ID] = p.Name
	}
	cut := ""
	if snap.ArchiveDays > 0 {
		cut = time.Now().AddDate(0, 0, -snap.ArchiveDays).Format(dateLayout)
	}
	for _, t := range snap.Tasks {
		archived := "否"
		if t.Status == "done" && t.DoneAt != "" && cut != "" && t.DoneAt < cut {
			archived = "是"
		}
		cw.Write([]string{
			projName[t.ProjectID], t.Title, t.Desc,
			statusText[t.Status], prioText[t.Priority],
			t.Due, t.DueTime, repeatText(t.Repeat), t.DoneAt, t.CreatedAt, archived,
		})
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		writeErr(w, http.StatusInternalServerError, "导出失败："+err.Error())
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="gokancal-tasks-`+stamp+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

/* ---------- 数据库备份与恢复 ---------- */

// handleBackup 下载一份当前库的干净快照（VACUUM INTO，已合并 WAL）
func (s *Store) handleBackup(w http.ResponseWriter, r *http.Request) {
	stamp := time.Now().Format("20060102-1504")
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", `attachment; filename="gokancal-`+stamp+`.db"`)
	w.Header().Set("Cache-Control", "no-store")
	// 先落头再写体：中途出错只能中断连接，不能改成 JSON 错误体
	if err := s.BackupTo(w); err != nil {
		log.Printf("备份失败：%v", err)
	}
}

// handleRestore 用上传的 .db 整库替换。只接受 application/octet-stream，
// 这是唯一能让浏览器跨站发不出去的 Content-Type（非 safelisted，必须预检 → 被 CORS 挡）。
func (s *Store) handleRestore(w http.ResponseWriter, r *http.Request) {
	if ct := strings.ToLower(r.Header.Get("Content-Type")); !strings.HasPrefix(ct, "application/octet-stream") {
		writeErr(w, http.StatusUnsupportedMediaType, "恢复请求需为 application/octet-stream")
		return
	}
	// 第二层：现代浏览器都会带 Sec-Fetch-Site，跨站来的直接拒；curl 之类没有这个头，放过
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		writeErr(w, http.StatusForbidden, "拒绝跨站恢复请求")
		return
	}
	snap, err := s.RestoreFrom(r.Body)
	if err != nil {
		code := http.StatusBadRequest
		if strings.Contains(err.Error(), "上限") {
			code = http.StatusRequestEntityTooLarge
		}
		writeErr(w, code, err.Error())
		return
	}
	log.Printf("数据库已从上传文件恢复：%d 个项目 / %d 个任务", len(snap.Projects), len(snap.Tasks))
	writeJSON(w, http.StatusOK, snap)
}

// ---------- MCP 桥接分发 ----------
//
// 二进制里带着 MCP 的源码与文档，通过 /mcp/ 提供，让 agent 能「就地取版本」：
// 服务端升级了，agent 取到的就是配套的那份，不必依赖外网，也不会版本错配。

// mcpVersion 从内嵌源码里读出桥接自报的版本（与主程序版本应当一致）。
// 故意不用 regexp：为了解析这一行把整个正则引擎（数百 KB）拖进二进制不值。
func mcpVersion() string {
	const key = `SERVER_VERSION = "`
	s := string(mcpPy)
	i := strings.Index(s, key)
	if i < 0 {
		return ""
	}
	s = s[i+len(key):]
	j := strings.IndexByte(s, '"')
	if j <= 0 {
		return ""
	}
	return s[:j]
}

// 版本是否自洽：开发构建（version=dev）不参与比较
func mcpSelfConsistent() bool {
	return version == "dev" || mcpVersion() == version
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var (
	mcpArchiveOnce sync.Once
	mcpArchiveData []byte
	mcpArchiveErr  error
)

// mcpArchive 把两个文件打成一个 tar.gz（运行时现压，不占二进制空间）。
// /mnt 卡上的空间很宽裕，这里图的是「下载一次就齐」。
func mcpArchive() ([]byte, error) {
	mcpArchiveOnce.Do(func() {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, f := range []struct {
			name string
			data []byte
		}{{"gokancal_mcp.py", mcpPy}, {"README.md", mcpDoc}} {
			if err := tw.WriteHeader(&tar.Header{
				Name: f.name, Mode: 0o644, Size: int64(len(f.data)), ModTime: time.Now(),
			}); err != nil {
				mcpArchiveErr = err
				return
			}
			if _, err := tw.Write(f.data); err != nil {
				mcpArchiveErr = err
				return
			}
		}
		if err := tw.Close(); err != nil {
			mcpArchiveErr = err
			return
		}
		if err := gz.Close(); err != nil {
			mcpArchiveErr = err
			return
		}
		mcpArchiveData = buf.Bytes()
	})
	return mcpArchiveData, mcpArchiveErr
}

func mcpServe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeErr(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	w.Header().Set("Cache-Control", "no-store")

	send := func(body []byte, ctype string) {
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if r.Method == http.MethodHead {
			return
		}
		w.Write(body)
	}

	switch r.URL.Path {
	case "/mcp/info.json":
		type fileEntry struct {
			Name   string `json:"name"`
			Size   int    `json:"size"`
			SHA256 string `json:"sha256"`
			URL    string `json:"url"`
		}
		archive, _ := mcpArchive()
		info := map[string]any{
			"mcpVersion": mcpVersion(),
			"appVersion": version,
			"commit":     commit,
			"buildAt":    buildAt,
			// 两端版本不一致时，agent 应当提示用户更新桥接文件，而不是硬跑
			"selfConsistent": mcpSelfConsistent(),
			"files": []fileEntry{
				{Name: "gokancal_mcp.py", Size: len(mcpPy), SHA256: sha256Hex(mcpPy), URL: "/mcp/gokancal_mcp.py"},
				{Name: "README.md", Size: len(mcpDoc), SHA256: sha256Hex(mcpDoc), URL: "/mcp/README.md"},
			},
			"archive":     "/mcp/gokancal-mcp.tar.gz",
			"archiveSize": len(archive),
			"updateHint":  "把 gokancal_mcp.py 覆盖到本机 MCP 配置指向的路径，然后重启 MCP 客户端",
		}
		body, err := json.MarshalIndent(info, "", "  ")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "生成信息失败")
			return
		}
		send(body, "application/json; charset=utf-8")

	// 桥接源码与文档一律「下载」而不是在浏览器里展开：
	// text/plain 会被浏览器当文本渲染，用户点了链接看不到文件落地，还容易手滑复制走半截。
	// nosniff 挡住浏览器按内容猜类型。
	case "/mcp/gokancal_mcp.py":
		w.Header().Set("Content-Disposition", `attachment; filename="gokancal_mcp.py"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		send(mcpPy, "text/plain; charset=utf-8")

	case "/mcp/README.md":
		w.Header().Set("Content-Disposition", `attachment; filename="gokancal-mcp-README.md"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		send(mcpDoc, "text/plain; charset=utf-8")

	case "/mcp/gokancal-mcp.tar.gz":
		archive, err := mcpArchive()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "打包失败")
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", `attachment; filename="gokancal-mcp.tar.gz"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(archive)))
		if r.Method == http.MethodHead {
			return
		}
		w.Write(archive)

	default:
		body := fmt.Sprintf(`GoKanCal MCP 桥接（版本 %s，主程序 %s）

  GET /mcp/info.json              版本、文件大小与 SHA256
  GET /mcp/gokancal_mcp.py        Python 桥接源码（本机放哪都行，MCP 配置指过去即可）
  GET /mcp/README.md              桥接说明与工具清单
  GET /mcp/gokancal-mcp.tar.gz    上面两个文件打个包

用法：下载 gokancal_mcp.py，用 GOKANCAL_URL 指向本服务后启动，例如
  GOKANCAL_URL=http://%s python gokancal_mcp.py
`, mcpVersion(), version, r.Host)
		send([]byte(body), "text/plain; charset=utf-8")
	}
}
