# AGENTS.md

本文件是本仓库对 **AI Agent / 协作者** 的硬约束（constraint spec）。
`README.md` 讲"这是什么、怎么用"；本文件讲"**什么必须做、什么绝对不许做**"。

> 与 `README.md` 冲突时以本文件为准。
> 要突破下面的任何一条 `H*` 硬约束，**先修改本文件并写明理由**，再改代码。不要在代码里"顺手"绕过。

---

## 1. 项目一句话

局域网自用的多项目待办应用 **GoKanCal**（Kanban + Calendar，中文名「板历」）：Go HTTP 服务 +
单文件内嵌前端 + SQLite，编译成**一个可执行文件**，同一份源码跑在 Windows x64、Linux x64、
IPQ4019（ARMv7/OpenWrt）上。

命名是**统一的**，改一处就要改全部：模块 `gokancal`、命令 `gokancal`、库 `gokancal.db`、
服务 `gokancal.service`、OpenWrt 脚本 `deploy/gokancal.init`、界面品牌 `GoKanCal`。
`todo` / `TodoList` 是旧名，**不得再出现在新增代码、路径、文档里**（`status=todo` 枚举、
CSS 变量 `--todo`、`tok` 之类业务枚举除外，那些不是项目名）。

## 2. 硬约束（Hard Rules）

| 编号 | 约束 | 原因 |
|---|---|---|
| H1 | **交付物必须是单文件二进制**。前端只能通过 `//go:embed web` 打进二进制，不得要求旁挂 `static/`、模板文件或运行时资源 | 部署目标是没有包管理器的 OpenWrt，拷一个文件就要能跑 |
| H2 | **`CGO_ENABLED=0` 必须能编译通过**。不得引入需要 CGO 的库（含 `mattn/go-sqlite3`） | 否则 ARMv7 交叉编译需要一整套工具链，得不偿失 |
| H3 | **前端零构建**：`web/index.html` 是单文件，手写 HTML/CSS/JS，不用 npm、不用打包器、不用框架、不用 CDN | 没有 Node 环境也要能改前端；离线环境要能跑 |
| H4 | **数据库读写只能出现在 `store.go`**。`main.go` 只做路由与 JSON 编解码，不得出现 SQL | 存储层是唯一可替换点，散落即失控 |
| H5 | **所有写接口返回全量快照**（`Snapshot{projects, tasks, seq}`）。不得改成增量 patch / 事件流 | 前端因此不需要任何合并逻辑，这是刻意选择 |
| H6 | **枚举值不得扩展或改名**：`status ∈ {todo, doing, paused, done}`、`priority ∈ {high, mid, low}`、`freq ∈ {none, daily, weekly, monthly, yearly}`。新增状态等于改前端四列结构 + 迁移已有数据，必须单独立项 | 前端列、配色、日历都硬编码依赖这四/三个值 |
| H7 | **循环任务的"生成下一次"只在服务端发生**（`Store.UpdateTask` → `nextTask`）。前端不得直接 `POST /api/tasks` 来模拟循环 | 多端同时操作会重复生成 |
| H8 | **ID 只能由 `meta.seq` 分配**（项目 `p<N>`、任务 `t<N>`，共用一个序列）。不得使用 uuid、时间戳或前端生成 ID | 现有数据、日志、URL 都依赖 `t105` 这种可读短 ID |
| H9 | **不新增第三方依赖**。当前唯一直接依赖是 `modernc.org/sqlite`；如需引入，必须在 PR 说明里给出"为什么标准库做不到" | 依赖越少，离线构建与 ARM 交付越稳 |
| H10 | `kanban-prototype.html` 是**只读设计稿**，不参与构建。改界面改 `web/index.html`，不要改它，也不要删 | 它是早期讨论的存档，删了无法追溯设计意图 |

## 3. 文件职责边界

| 文件 | 只负责 | 禁止塞进来 |
|---|---|---|
| `main.go` | 参数解析、`http.ServeMux` 路由、`/api/` 分发、JSON 读写、embed、优雅退出、`no-store` 头 | SQL、业务规则、循环推算 |
| `store.go` | 数据模型、建表与迁移、全部 SQL、事务、循环规则推算 | HTTP 相关代码、`json` 以外的序列化 |
| `web/index.html` | 全部 UI 与前端逻辑（样式、渲染、交互、与服务端通信） | 业务数据的持久化（**不再使用 localStorage 存业务数据**） |
| `build.sh` / `Makefile` | 三平台构建 + `SHA256SUMS` + 版本注入 | 平台相关的硬编码路径 |
| `deploy/gokancal.init` | OpenWrt procd 启动脚本 | 业务配置 |
| `res/` | 应用图标源文件 `gokancal.svg` 与派生 PNG/ICO | 业务代码 |
| `dist/` | 构建产物，不手工编辑 | 源码、临时文件 |

## 4. 数据模型与不变量

### 4.1 表结构（`store.go` 的 `schemaStmts`）

```
meta(k, v)                                        -- seq / 配置 / series_backfill / sanitize_ver / views_ver
projects(id, name, color, created_at, deleted_at)
tasks(id, project_id, title, descr, status, priority,
      due, due_time, repeat_rule, series_id, created_at, done_at, rolled, deleted_at)
索引：idx_tasks_project(project_id)、idx_tasks_due(due)、idx_tasks_status(status)、idx_tasks_series(series_id)

视图（读出口，见 §4.4）：
projects_live = projects WHERE deleted_at = ''
tasks_live    = tasks    WHERE deleted_at = ''
```

### 4.2 不变量（改代码时必须仍然成立）

1. **日期是纯字符串**，格式固定 `YYYY-MM-DD`；时间固定 `HH:MM`。字典序即时间序，不要改成 Unix 时间戳或 `time.Time` 落库。
2. `due` 允许为空（无截止日）。**日历落点口径**：未完成任务落在 `due`（空则不进日历，但进看板）；
   已完成任务落在 `doneAt`（`doneAt` 空退回 `due`，两者都空才不进日历），已完成卡片不显示 `dueTime`。
   改这条要同步 `calAnchor()` 与 README 的日历描述。
3. `status = done` 时 `done_at` 必须非空；`status != done` 时 `done_at` 必须为空。这条由 `normalizeTask` / `UpdateTask` 维护。
4. `rolled = 1` 表示"这张循环卡已经滚动生成过下一次"。`nextTask` 见到 `rolled` 直接返回 false —— **这是防重复生成的唯一保险，不要删**。
5. `repeat_rule` 存 JSON 字符串，读取时必须过 `normalizeRepeat()`（非法 `freq` 归零为 `none`、`every < 1` 修正为 1、`until` 格式错误则清空）。前端传来的数据不可信。
6. 空值统一用**空字符串**，不要用 `null`（`Repeat.Weekdays` 例外：读取后保证是 `[]int{}` 而非 nil，序列化成 `[]`）。
7. `seq` 单调递增、跨项目与任务共用。初始为 100，新增记录从 101 起。
8. `meta` 里除 `seq` 外还有四个配置键：`archive_days`（默认 30，0 = 关闭，0–3650）、`warn_hours`（默认 24，1–720）、`warn_days`（默认 3，1–60）、`default_view`（`board` / `calendar`）。**归档不是数据库字段**，而是"`status=done` 且 `done_at` 早于今天减 N 天"的计算结果；因此不要为了归档新增列或改写 `status`，恢复归档也只是把状态改回 `todo`。
9. `series_id` 是**平铺的组标识**（不是父子指针）：同一循环的历次共享，一次性任务为空字符串。生成下一次时必须整行复制带走，不要重新分配。`meta.series_backfill` 记录历史归并已跑过。
10. 迁移顺序固定为「建表 → `alterStmts` 补列 → `indexStmts` 建索引」。老库没有新列时，索引语句先跑会直接让服务起不来（已踩过）。
11. 配置的读写都走 `readState` / `SetSettings`：读取必须有默认值兜底（`metaInt` / `metaStr`），写入必须校验范围。`SetSettings` 的字段是指针，`nil` = 不改，不要把它改成"整体覆盖"语义。

### 4.3 循环语义（当前已确认的产品定义）

- **不回溯**：起始日期 = 用户填的截止日期，序列从它往后推。逾期 3 天的每日任务完成后，下一次排在**明天**而不是昨天。
- **月末夹取**：31 号的任务遇到 2 月落在 28/29 号（`addMonthsClamped`）。
- **`until` 含当天**：`until = 2026-12-31` 表示 12/31 仍会出现，再往后停。判断条件是 `next.Due > until` 才终止。
- **`weekdays` 多于一个时忽略 `every`**，按周内轮转。
- 完成 → 原卡留在 `done` 并 `rolled = 1`，同时在 `todo` 新建一张；两步在**同一个事务**里。

### 4.4 软删除与回收站（1.1.0）

- **删除是软删**：`DeleteTask` / `DeleteSeries` / `DeleteProject` 只把 `deleted_at` 写成当天，
  行仍在库里。只有 `PurgeTask` / `PurgeProject` / `EmptyTrash` 才是真 `DELETE`。
- **读活数据一律走 `projects_live` / `tasks_live` 视图，禁止写裸表名做活数据查询。**
  这是硬约束：漏加过滤条件会造出"看板看不见、归档也没有"的幽灵数据。视图把过滤条件收敛到一处，
  且若把写语句误指到视图，SQLite 会直接报错（视图不可写），比静默出错好得多。
- 视图带 `rowid AS _rid` 别名：视图本身没有 rowid，卡片顺序要靠 `ORDER BY _rid` 保持插入序
  （按 `id` 字典序排会让 `t99` 跑到 `t100` 后面）。
- 视图定义改动时把 `viewVer` 常量 +1，启动会 `DROP`+重建一次；版本一致则不碰 `sqlite_master`
  （避免每次启动写库）。
- **级联关系靠 `project_id` 推断**，没有额外字段：删项目时把项目与其下任务打上同一个
  `deleted_at`；恢复项目时按 `project_id` 把任务一起恢复。所以任务必须保留原 `project_id`。
- `RestoreTask` 若发现所属项目也在回收站，会**连项目一起恢复**——否则会出现"侧栏没有该项目、
  但在全部项目下能看见"的孤儿任务。
- 回收站里的任务**不可编辑**：`loadTask` 走 `tasks_live`，编辑已删任务返回 404。
- `projectExists` 走 `projects_live`，所以往已删项目里建任务会被拒。
- 清空回收站**不做 `VACUUM`**：整库重写在 TF 卡上是笔不必要的写，空间会被后续写入复用。
- 回收站**没有自动过期清理**，只能手动清空——宁可让用户明确知道删了什么，也不在背后悄悄丢数据。

## 5. HTTP 契约

| 方法 | 路径 | 请求体 | 响应 |
|---|---|---|---|
| GET | `/api/state` | — | `Snapshot` |
| GET | `/api/version` | — | `{version, commit, buildAt}` |
| GET | `/api/export` | `?format=json`（默认）/ `csv` | 文件下载（`Content-Disposition: attachment`） |
| POST | `/api/projects` | `{name, color}` | `Snapshot` |
| PUT | `/api/projects/{id}` | `{name, color}`（空字符串表示不改该字段） | `Snapshot` |
| POST | `/api/tasks` | `Task` | `Snapshot` |
| PUT | `/api/tasks/{id}` | `Task`（全量覆盖，不是 patch） | `Snapshot`，可能是 `Snapshot + {spawned}` |
| DELETE | `/api/tasks/{id}` | — | `Snapshot` |
| DELETE | `/api/series/{id}` | — | `Snapshot` |
| GET | `/api/backup` | — | SQLite 文件下载（`VACUUM INTO` 快照） |
| POST | `/api/restore` | 原始 `.db` 二进制 | `Snapshot`；校验失败 400，旧库不动 |
| PUT | `/api/settings` | `{archiveDays?, warnHours?, warnDays?, defaultView?}`，指针字段语义：不传 = 不改 | `Snapshot` |
| DELETE | `/api/tasks/{id}` | — | `Snapshot`（**软删除**：进回收站） |
| DELETE | `/api/series/{id}` | — | `Snapshot`（软删除整串，只标记活着的） |
| DELETE | `/api/projects/{id}` | — | `Snapshot`（软删除项目，**级联**标记它下面的任务） |
| POST | `/api/trash/task/{id}` | — | `Snapshot`（从回收站恢复；项目若也被删则一并恢复） |
| POST | `/api/trash/project/{id}` | — | `Snapshot`（恢复项目并连带它下面被删的任务） |
| DELETE | `/api/trash/task/{id}` | — | `Snapshot`（彻底删除，不可恢复） |
| DELETE | `/api/trash/project/{id}` | — | `Snapshot`（彻底删除项目及其任务） |
| DELETE | `/api/trash` | — | `Snapshot`（清空回收站） |

- **`Snapshot` 在 `State` 之外恒带 `trash` 字段**（`{projects, tasks}`，含 `deletedAt` 日期），
  前端据此渲染回收站视图与计数。导出接口会把 `trash` 置空——导出的永远是"活数据"。

- **错误统一**：`{"error": "中文说明"}`，400 参数问题 / 404 记录不存在 / 405 方法不支持 / 415 非 JSON。
- **写接口的入参校验**（2026-12 审计后补上，别再删）：
  `due` 必须 `YYYY-MM-DD` 或空、`dueTime` 必须 `HH:MM` 或空、`projectId` 必须存在（更新时只在换了项目才校验）。
  这三条不只是"数据干净"问题：`dueTime` 会原样拼进前端卡片脚注与日历 chip，不校验等于开了存储型 XSS。
  项目颜色过 `sanitizeColor()`，非法值退回 `#8A8A83`。
- **写接口只收 `application/json`**：`readJSON` 会拦 `text/plain`。跨站"简单请求"不带 `application/json`，
  这样能顺手挡掉浏览器里其它页面发起的写入（本项目没有鉴权，这条是唯一的护栏）。
- `PUT /api/tasks/{id}` 是**全量覆盖**：前端必须回传所有字段（`taskBody()` 已这么做）。漏传字段会被当成"改成空值"。这是已知设计，不要擅自改成 PATCH 语义。
- `spawned` 只在"本次请求真的生成了下一次"时出现，格式 `{due, dueTime, title}`。前端据此提示，不做二次推断。
- 响应一律 `Cache-Control: no-store`；`/` 与 `*.html` 额外加 `no-store`，防止升级后拿到旧页面。
- 请求体上限 1MB（`MaxBytesReader`）。

### 5.1 非 `/api` 的对外端点

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/mcp/info.json` | MCP 桥接版本、文件大小、SHA256、`appVersion`/`selfConsistent` |
| GET | `/mcp/gokancal_mcp.py` | 内嵌的桥接源码（`text/plain`，明文） |
| GET | `/mcp/README.md` | 内嵌的桥接文档 |
| GET | `/mcp/gokancal-mcp.tar.gz` | 上面两个文件打包（**运行时**用 `compress/gzip`+`archive/tar` 现压，不占二进制） |
| GET | `/mcp/` | 人读的端点说明 |

- 这两个文件通过 `//go:embed mcp/gokancal_mcp.py mcp/README.md` 进二进制，**内嵌原样字节、不预压缩**。
  预压缩只省 15.5KB（0.15%），却要在构建期多一道"先生成 .gz"的步骤，且改完 `.py` 忘了重压会静默发出旧文件。
- **桥接版本必须与主程序版本一致**：`mcp/gokancal_mcp.py` 的 `SERVER_VERSION` 由
  `TestMCPVersionMatchesBuildDefault` 对着 `build.sh` 的默认版本把关。升版本时两处一起改。
- MCP 侧在每次 `tools/call` 前探 `/api/version`（缓存 60 秒），两端「主.次」不一致就 `isError` 拒绝，
  `server_info` 工具自身豁免。补丁位不同（1.3.0 ↔ 1.3.1）放行——修 bug 不改接口形状。

## 6. 前端约束

- 单文件、单 `<script>`、无外部请求（除同源 `/api/*`）。不许引入 CDN 字体/图标/库。
- 状态是**服务端单一真源**：任何写操作拿到 `Snapshot` 后整体重绘（`load()` / `push()` / `refresh()`）。不要在前端维护第二份可变状态去"乐观更新"，除非同时实现回滚。
- 渲染函数按区块划分（`renderBoard` / `renderCalendar` / `renderSidebar` / `render`），新增 UI 要放进对应区块，不要在事件回调里拼大段 HTML。
- 所有插入 HTML 的用户数据必须过 `esc()`。`innerHTML` 只允许拼接已经过 `esc()` 的字段。
- **日期/时间一律用自绘控件**：`.dt-btn`（显示）+ `#picker`（浮层）。真正的值仍存在 `#fDue` / `#fTime` / `#fUntil` / `#dFrom` / `#dTo` 这些 **hidden input** 里，所以读取逻辑（`$('#fDue').value`）照旧。不要再加回 `<input type="date">` / `type="time"`：原生控件样式无法定制、各浏览器不一致。
- 改动 hidden input 的值后必须调用 `syncDT()`，否则按钮上的文字不会更新（`render()` 已兜底调用一次）。
- 已完成列的分组折叠在 `doneBody()`（今天 / 昨天 / 更早）。`doneFold` 只存在内存，不要为了"记住状态"把 UI 偏好写进业务数据。
- 归档由 `isArchived()` 统一判定，`baseList()` 里已经排除；看板、日历、统计、侧栏计数都靠它。任何新增的列表源都必须先过滤归档，否则会出现"看板里看不到、归档里也没有"的幽灵任务。
- 导出是**只读**行为：`handleExport` 只调 `Snapshot()`，不写库。JSON 给人还原、CSV 给人看（含 BOM、中文表头、把 repeat 规则翻成"每 2 周 周一、周三 至 2026-12-31"），两者字段口径要对齐 `Task` 结构体，加字段时两边一起改。
- 四列宽度是 `flex:1 1 0; min-width:238px`，靠 CSS 变量 `--col-bg` 区分底色；不要在 JS 里写死列宽，也不要给单列写死背景色。
- 紧急度阈值（`db.warnHours` / `db.warnDays`）来自服务端设置，`urgencyOf()` 与筛选栏图例都读它，不要在代码里重新写死 24 / 72 小时。
- 全局设置面板是 `#setWrap`，与任务弹窗共用 `#mask`；两者互斥，关闭时注意别把对方的遮罩关掉（见 `closeSettings`）。
- **颜色只能取 CSS 变量**：主题靠 `:root` / `:root[data-theme="dark"]` 两套变量切换。新增样式禁止写死十六进制色（尤其 `#fff` 当背景），否则暗色下会出现白块。语义变量：`--card`（卡片面）、`--sunken`（内凹/列底）、`--hover`、`--tint`、`--on-strong`（深色底上的字）、`--ubg-*`/`--ubd-*`/`--uc-*`（紧急度四档）。
- 紧急度底色由 `urgencyOf()` 返回 `var(--ubg-<kind>)` 这类变量名，**不要改回十六进制**——那样切主题就得重渲染全部卡片。
- 主题偏好存 `localStorage['gokancal-theme']`（`auto`/`light`/`dark`），这是 UI 偏好、不是业务数据，允许放在浏览器端；不要挪到服务端 `meta` 里。
- 「任务」页的排法（看板 / 列表）同理存 `localStorage['gokancal-layout']`（`board`/`list`）。
  注意与服务端的 `defaultView` 分工：**defaultView 只决定打开哪个标签页**（`list`/`calendar`），
  具体排法归浏览器。两者名字都带 list，但含义不同，别混。
- 底部状态栏是 `#statusbar`，内容是「连接状态 / 版本 / 项目·任务计数 / 同步时间 / 主题切换」。版本来自 `/api/version`，不得写死在 HTML 里。
- **通用类名必须带作用域**：`.empty` 曾同时用于「列内空态占位」和「日期按钮的未设置文字」，结果虚线边框 + 16px 内边距长到了按钮文字上（表现为按钮外面多一圈虚线）。空态占位已收窄为 `.col-body > .empty`，日期文字的修饰类改名为 `.is-empty`。新增 `.empty` / `.active` / `.on` 这类通用名之前先 `grep` 一遍。
- 滚动条样式统一由全局 `::-webkit-scrollbar`（7px / 圆角 / 透明轨道）控制，不要给单个容器写更粗的滚动条；紧凑浮层（`.pk-col`）用 `scrollbar-width:none` 直接隐藏。
- 列表卡片、日历 chip 的点击统一走**事件委托**，不要给每个节点绑 listener。
- 时间/紧急度的重算由 1 分钟定时器 + `visibilitychange` 驱动；不要在渲染里做 `setInterval`。
- 移动端目前**不支持拖拽**（HTML5 drag 在触屏无效），这是已知限制，改的话换 pointer events。

## 7. 编码规范

**Go**
- `gofmt` 必过；`go vet ./...` 必过。
- 错误返回中文、`fmt.Errorf("...: %w", err)` 包装；**不要 `panic`**（`main` 启动失败可以 `log.Fatal`）。
- 所有导出方法签名为 `(Snapshot, error)` 或 `(Snapshot)`；新增写操作必须 `s.mu.Lock()` + 事务。
- SQL 里的列名用 `snake_case`，Go 字段用 `CamelCase` 显式映射，不依赖 ORM。
- 不要用 `time.Now()` 直接比较做业务判断而不取"当天零点"：参考 `nextOccurrence` 里 `todayT` 的写法。

**前端 JS**
- ES2017 语法以内（目标环境是浏览器直跑，不转译）；2 空格缩进；语句带分号。
- 函数名用小驼峰，DOM id 用小驼峰（`fDue`、`btnSave`），CSS class 用短横线。
- 不引入 `class` / 模块化；保持现有的函数 + 闭包风格。

## 8. 改完必须跑的验证

```bash
# 1. 静态检查
gofmt -l .            # 必须无输出
go vet ./...

# 2. 本机构建
go build -o /tmp/gokancal-check .

# 3. 前端脚本语法（从单文件里抽出 <script> 再检查）
python - <<'EOF'
import io
s = io.open('web/index.html', encoding='utf-8').read()
i, j = s.rfind('<script>'), s.rfind('</script>')
io.open('/tmp/app_check.js', 'w', encoding='utf-8').write(s[i+8:j])
EOF
node --check /tmp/app_check.js

# 4. 三平台 + 校验和
VERSION=x.y.z ./build.sh

# 5. 冒烟：起服务 → 取快照 → 完成一条循环任务
./dist/gokancal-linux-amd64 -addr :8099 -db /tmp/smoke.db &
curl -s localhost:8099/api/state | head -c 200
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"projectId":"p2","title":"巡检网关在线状态","status":"done","priority":"mid","due":"2026-12-08","dueTime":"09:00","repeat":{"freq":"daily","every":1,"weekdays":[]}}' \
  localhost:8099/api/tasks/t13 | grep -o '"spawned":{[^}]*}'
```

**两条回归用例**（改动循环逻辑后必跑，这是最容易回归的地方）：

1. `freq=daily, every=1, until=<起始+2天>`：连续完成 3 次，第 3 次后 `spawned` 必须消失。
2. `freq=weekly, weekdays=[5]`：日历投影必须落在周五，且跨月仍然正确。

## 9. 会被拒收的改动（红线）

- 修改 `/api/*` 的路径、字段名、错误结构
- 引入前端框架 / 构建链 / CDN 资源
- 把 SQL 或循环规则搬进 `main.go`
- 把业务数据写进 `localStorage`（原型遗留做法，已废弃）
- 删除或绕过 `rolled` 标记
- 用 CGO 或系统 sqlite
- 在 PDF/文档类场景外引入"为了以后扩展"的抽象层（本项目的价值在于薄）
- 未经说明就扩展枚举值、改数据表列名
- 提交 `dist/` 之外的二进制，或把 `gokancal.db`、`-wal`、`-shm` 提交进仓库

## 10. 交给评审 Agent 的检查清单

评审时优先看这几条 —— 它们是当前实现的薄弱处，不是"可能有问题"，而是"已知可能有问题"：

1. **循环规则存在两份实现**：服务端 `nextOccurrence`（`store.go:1264`）与前端 `stepOccur`（`web/index.html:1054`，用于日历预排）。两者必须对同一规则给出相同结果。**任何规则改动必须同时改两处**，并跑 `go test ./...`。这是本仓库最大的维护风险。
2. **`nextOccurrence` 的相位与快进**：`daily`/`weekly` 逾期时是否保住周期相位、`advanceMonths` 的月末夹取是否对，值得推演一遍（`addMonthsClamped` 曾因"取上个月最后一天"把 1/31 排到 3/3，已被单测钉住）。
3. **`Snapshot()` 读失败时返回空状态**（`store.go:568`），`/api/state` 已改用 `SnapshotErr()`（`store.go:580`）返回 500；`Snapshot()` 现在只用于内部兜底，不要再往"数据是唯一产物"的接口上套。
4. **自动化测试**：`store_test.go` 已覆盖 `normalizeRepeat`/`nextOccurrence`/`nextTask`/字段校验；改循环逻辑后先跑。`UpdateTask` 的循环分支（事务内生成下一次）仍缺单测。
5. **`PUT /api/tasks/{id}` 是全量覆盖**（见 §5）：实现从 `old` 起步，覆盖前端回传的字段，`id`/`seriesId`/`createdAt`/`rolled` 从库里保留——**比"漏传即清空"更安全**。`doneAt` 自 1.0.1 起**可被客户端传值**（手动修正完成时间），但必须过 `validDate`；`status=done` 且未传/非法时落今天，`status≠done` 一律清空（不变量 §4.2.3）。
6. **并发**：`Store.mu` + `SetMaxOpenConns(1)` 把并发压成串行，正确但吞吐受限。`RestoreFrom` 的临时文件写和校验已挪进锁内并改用唯一名，无锁外写。
7. **XSS**：检查所有 `innerHTML` 拼接点，用户可控字段（`title`、`desc`、`dueTime`、颜色、项目名）是否都过了 `esc()` / `cssColor()`；`sanitizeAll()` 是恢复库的落地兜底。
8. **可移植性**：`file:` DSN 在 Windows 的做法（`filepath.ToSlash`）是否会破坏 UNC 路径 `/` 或盘符；OpenWrt 上 `/mnt/sda1` 这类只读挂载点启动失败是否有清晰报错。

## 11. 已知技术债与未实现项

- **循环实现已统一为"保留相位"**（2026-12 评审后）：`nextOccurrence` 与 `stepOccur` 都从起始日按周期往后推，
  逾期不丢失相位（`daily every=7` 起始 12-01 今天 12-09 → 12-15，不是"今天+7"）。weekly 单周几对齐目标周几后
  **不再**补 `7*(every-1)`，多周几忽略 `every` 按周内轮转。月度/年度用 `advanceMonths` 先整跳再推进，
  久远起始日不再停在过去（1900 年的月度任务现在排到今天之后）。
  **改任何一边必须同步改另一边，并跑 `store_test.go` 里的循环用例。**
- 备份临时文件落在系统临时目录（`os.CreateTemp("", ...)`），OpenWrt 的 `/tmp` 是内存盘：
  库很大时 `VACUUM INTO` 可能因空间不足失败（失败会返回 500，不会给半截文件）。
- 恢复时的兜底副本写 `gokancal.db.pre-restore`，成功后被删；若进程在 恢复/回滚 之间被杀，需要人工确认这文件是否要还原。
- 循环规则的结束条件只支持"到某天"（`until`），不支持"共 N 次"。
- 项目不能删除 / 改名以外的管理（无归档、无排序）。
- 已完成列只按"今天 / 昨天 / 更早"分组，没有"按项目 / 按完成人"等其它维度；「更早」展开状态不持久化。
- 自绘日期/时间浮层无键盘导航（无 Tab 进入、方向键选择），只有鼠标/触屏点选。
- 日历不能拖拽改期；移动端不能拖拽换列。
- 无鉴权、无 CORS、无 HTTPS —— 定位是局域网自用。写接口靠 `application/json` 拦跨站 simple request，
  restore 靠 `application/octet-stream` + `Sec-Fetch-Site`；这是纵深防御，不是替代鉴权。
- 前端约 1200 行单文件，靠注释分区维持可读性；继续膨胀前应先讨论是否拆多文件 + 引入极简构建（需先改本文件 H3）。
- 无实时同步：切回标签页时拉一次快照，多端并发编辑是"后写覆盖"。

## 12. 变更流程

1. 改代码 → 跑第 8 节全部验证。
2. 版本号用于构建注入（`VERSION=x.y.z ./build.sh`），产物带 `-version`；小改动升 patch。
3. 同步更新 `README.md`（接口 / 规则 / 参数变化必须写）与本文件（约束或已知债务变化必须写）。
4. `dist/` 三个产物 + `SHA256SUMS` 一起更新，`sha256sum -c SHA256SUMS` 必须全 OK。
5. 交付说明里要写清：改了什么、验证到什么程度、**哪些没验证**。不允许把"没编译过"说成"已通过"。

## 13. 验证环境

> 内网自建一台 Linux 测试机（Debian）即可完成构建与实跑验证，含 `qemu-user-static` 以便直接执行 ARMv7 产物。
> 具体主机、账号、路径属部署细节，不入库；部署时自行填写。

- 源码主本在开发机，同步方式为 tar 打包后覆盖（本项目历史上一度未走 git）。
- 不要在测试机上做仓库改造；线上服务重启用 `systemctl restart gokancal`。
