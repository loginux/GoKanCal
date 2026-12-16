# GoKanCal · 板历

<img src="res/icon_128.png" width="72" align="right" alt="GoKanCal">

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![build](https://github.com/loginux/GoKanCal/actions/workflows/build.yml/badge.svg)](https://github.com/loginux/GoKanCal/actions/workflows/build.yml)
[![version](https://img.shields.io/github/v/tag/loginux/GoKanCal?label=version)](https://github.com/loginux/GoKanCal/releases)
[![changelog](https://img.shields.io/badge/changelog-查看-informational)](CHANGELOG.md)

浏览器里用的多项目待办应用。**GoKanCal = Kanban + Calendar**，两个核心视图：看板与日历。
项目下挂任务，四个状态列（待办 / 进行中 / 挂起 / 已完成），另有日历视图按日期排布（未完成看截止日，已完成回填到完成当天），
支持项目与时间筛选、按剩余时间自动变色、循环任务（含结束日期）。

> 任务，既能排板，也能上历。

整个应用是**一个可执行文件**：HTTP 服务、前端页面、SQLite 存储全在里面，不依赖数据库服务、
不需要 Node/Python 运行时。Windows x64、Linux x64、IPQ4019（ARMv7/OpenWrt）跑的是同一份源码。

命令名 `gokancal`，数据库默认 `gokancal.db`。当前版本 **1.3.4**。

## 界面

顶部四个标签：**任务 / 日历 / 归档 / 回收站**。其中「任务」页有两种排法——看板看状态，
列表看时间，两者共用同一套筛选（项目、时间、搜索），随时切换不丢条件。

### 看板

![看板视图](docs/screenshots/board-light.png)

四列状态，拖拽换列即改状态。卡片左侧色条是优先级（红/黄/蓝），底色按截止时间自动分档——
**逾期红、24 小时内橙、3 天内黄、其余白**，扫一眼就知道今天该先干哪个。已完成列按
「今天 / 昨天 / 更早」自动分组，用得再久也不会越堆越长。

### 列表

![列表视图](docs/screenshots/list-light.png)

同一份数据的另一种排法：按**逾期 / 今天 / 本周 / 以后 / 无日期 / 已完成**分组平铺，
一屏能扫二十多条，适合"把这个项目还剩什么过一遍"。行内直接勾选完成，点行开详情；
紧急度配色与看板一致。

### 日历

![日历视图](docs/screenshots/calendar-light.png)

同一个任务的另一面：未完成的任务按截止日期铺到月历上，颜色沿用紧急度规则，今天单独打点；
**已完成的任务回填到完成当天**（不再留在原截止日，也不显示原截止时刻）。
**循环任务会投影到未来的每一次**（图中「每周例会纪要」出现在每个周五，带循环标记），
不用等它生成就能看到后续安排。右上角会提示本月有几个循环投影、几个无日期未显示。

### 回收站

![回收站](docs/screenshots/trash-light.png)

删除不是销毁：删任务、删整串、删项目都会先落到这里（项目被删时，它下面的任务跟着一起进来）。
每一项都能「恢复」或「彻底删除」；恢复项目会把它下面的任务一并恢复。只有你在设置里点
「清空回收站」才会真删——回收站**不会自动过期**，不会在背后悄悄丢数据。

### 深色主题

![深色主题](docs/screenshots/board-dark.png)

浅色 / 深色 / 跟随系统三档，底部状态栏一键切换。配色全部走 CSS 变量，
键盘、折叠、拖拽这些交互在暗色下行为一致。

### 关于 / MCP 接入

![关于面板](docs/screenshots/about-light.png)

顶栏 ⓘ 打开。除了版本与构建信息，这里放的是**给 AI agent 的接入材料**：桥接文件地址、
以及一段**可直接复制的提示词**（主机、端口、版本号都已填好，粘给 agent 就能自己下载配置）。
之所以从服务端发，是因为桥接文件内嵌在二进制里——服务端升到哪个版本，取到的就是哪个版本，
不依赖外网，也不会出现"桥接比服务端旧"的错配。

## 功能

**看板视图**
- 四列状态，卡片拖拽换列即改状态；列头实时计数
- 卡片左侧色条 = 优先级（高/中/低），底色 = 紧急度（逾期红 / 24h 内橙 / 3 天内黄 / 其余白）
- 右上角小圆圈一键完成，不用开弹窗
- 列底输入框直接敲标题回车连续添加
- **已完成列自动分组**：今天 / 昨天 直接铺开，「更早」默认折成一行，点开才展开并按天分组——用久了不会越堆越长
- **完成时间可手动修正**：任务改为「已完成」时自动记当天，之后可在详情里改成实际完成的那天（补记 / 改错）
- 已完成卡片脚注显示「截止 12/20 · 完成 12/15」（绝对日期，跨年带年份，不带原截止时刻）；未完成仍只显示截止日
- 卡片脚注放不下时整段换到第二行右对齐，不挤压项目标签
- 四列按可用宽度均分，底色各不相同（待办中性、进行中偏蓝、挂起偏黄、已完成偏绿），只作区分不抢眼

**列表视图**
- 与看板同属「任务」页，右上角一键切换，筛选条件不变
- 按逾期 / 今天 / 本周 / 以后 / 无日期 / 已完成分组，一组一条时间线
- 行内可直接勾选完成；紧急度、项目、循环标记与看板一致
- 分组顺序固定按时间推进，不会因为改状态把行跳来跳去

**归档**
- 已完成超过 N 天（默认 **30 天**，可在设置里改成 7 / 14 / 30 / 90 / 180 / 365 天或关闭）的任务
  自动从看板、日历和统计里消失，收到「归档」视图
- 归档是**计算规则，不改数据**：库里仍是 `status=done`，随时能在归档里查、点开编辑、或一键「恢复为待办」
- 归档列表按月份分组，带独立搜索框，左侧项目筛选同样生效

**回收站**
- 删除任务、删除整串、删除项目都是**软删除**：东西先进「回收站」视图，不立刻消失
- 项目被删时，它下面的任务一起进回收站；恢复项目会**连带把任务都恢复回来**
- 单项可「恢复」或「彻底删除」；设置面板里可一键「清空回收站」（二次确认 + 条数）
- 回收站**不会自动过期**——只有你明确清空才会真删，不会在背后悄悄丢数据

**设置**（顶栏右侧滑杆图标，全局生效，存在服务端）
- **归档**：已完成超过多少天自动收起；可选「永不归档」
- **紧急度**：多少小时内标橙、多少天内标黄（影响卡片底色与筛选栏图例，默认 24 小时 / 3 天）
- **默认视图**：每次打开先显示「任务」还是「日历」
- **数据导出**：JSON 全量备份 / CSV 给 Excel（导出的是活数据，不含回收站）
- **回收站**：显示待清理数量，可一键清空

**日期与时间**
- 不用浏览器原生 `<input type="date">`（各浏览器样式不一，且无法定制），改为自绘控件：
  字段显示成「12/8 周二」「09:00」，点开是自己的日历浮层与时分选择列
- 日历浮层支持翻月、今天、清除；时间浮层是 24 小时制两列滚动，点即时生效，「现在」一键取当前时间

**日历视图**
- 6×7 月视图，周一开头，今天黑色圆点标记，`‹ ›` 翻月
- 点空白格 = 在那天新建（截止日期自动填好）
- 循环任务按规则**铺满整个可见区间**（虚线与半透明表示"预排"，不是真实存在的卡片）
- 已完成任务回填到完成当天；没有完成日的旧数据退回截止日；循环预排只针对未完成任务
- 一格放不下折成「+N 更多」，点开浮层看当天全部

**筛选**
- 侧栏按项目筛（显示未完成数），顶栏搜索标题与描述
- 侧栏项目**右键** → 重命名 / 删除（改名行内编辑，删除带任务数确认并进回收站）
- 时间：全部 / 今天 / 本周 / 本月 / 已逾期 / 自定义区间（按截止日算）
- 项目 + 时间 + 搜索可叠加；日历视图下时间筛选自动隐藏（月历本身即时间维度）

**循环任务**
- 每天 / 每周（可多选周几）/ 每月 / 每年，支持「每 N 个」
- 可选结束日期，到点后不再生成
- 完成后原卡留在已完成列，同时生成下一次；底部提示「已完成 · 下一次排到 明天 09:00」

**MCP 接入（给 AI agent 用）**
- 桥接文件随二进制分发，`/mcp/gokancal_mcp.py` 取到的永远与服务端同版本
- 13 个工具：增删改查任务与项目、回收站恢复、读写配置、版本自检
- **调用前做版本门禁**：两端「主.次」不一致直接拒绝，并指出该升哪一侧；`server_info` 自身豁免
- 删除走软删除（进回收站），彻底删除**故意不开放给 agent**——不可逆操作只留界面入口
- 关于面板里有一段可复制的提示词，用户不必自己研究 mcp.json 怎么填

## 目录

```
main.go                HTTP 服务、路由、embed（前端 + MCP 桥接）、优雅退出
store.go               数据模型、SQLite 建表与读写、循环推算
mcp_test.go            桥接分发与版本一致性的测试
web/index.html         前端（单文件，样式 + 逻辑）
web/favicon.*          站点图标：svg（主用）/ 32px png / 180px apple-touch / 小 ico 兜底，随 embed 打包
deploy/gokancal.init   OpenWrt procd 启动脚本
build.sh               一次产出三个平台 + SHA256SUMS
Makefile               同上，习惯用 make 的话
AGENTS.md              给 AI Agent / 协作者的硬约束与评审清单
CHANGELOG.md           版本更新记录
LICENSE                MIT 许可证
mcp/gokancal_mcp.py    MCP 桥接（把 HTTP API 包成 agent 可调用的工具，随二进制分发）
mcp/README.md          桥接的工具清单与版本口径
docs/screenshots/      README 用的界面截图（不参与构建）
dist/                  构建产物
res/                   应用图标：gokancal.svg 源文件、gokancal.ico、各档 PNG
kanban-prototype.html  早期设计原型，仅存档，不参与构建
```

## 构建

唯一直接依赖是 pure-Go 的 SQLite 驱动 `modernc.org/sqlite`，**不涉及 CGO**。`go.mod` / `go.sum`
已锁好版本，直接构建即可。

```bash
go build -o gokancal.exe .       # 当前平台
VERSION=1.3.4 ./build.sh         # 三个平台，产物在 dist/
make all                         # 同上
```

该驱动要求 Go 1.26；本机版本低时 `go build` 会自动下载对应 toolchain（需联网一次）。
完全离线构建请预先备好 toolchain，或降低 `go.mod` 的 `go` 指令并选用兼容的驱动版本。

手工交叉编译：

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/gokancal-windows-amd64.exe .
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/gokancal-linux-amd64 .
CGO_ENABLED=0 GOOS=linux   GOARCH=arm   GOARM=7 go build -trimpath -ldflags "-s -w" -o dist/gokancal-linux-armv7 .
```

`CGO_ENABLED=0` 是关键：静态二进制不挑 glibc / musl，拷进 OpenWrt 直接跑。
`GOARM=7` 对应 IPQ4019 的 Cortex-A7（ARMv7-A + VFPv4/NEON）。

产物实测：单文件约 **11MB**；ARMv7 版在 systemd 下内存峰值 **6.7MB**。

## 运行

```bash
./gokancal -addr :8080 -db gokancal.db
# 或 Windows 双击 gokancal-windows-amd64.exe
```

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-addr` | `:8080` | 监听地址。局域网访问保持 `:8080`；只给本机用写 `127.0.0.1:8080` |
| `-db` | `gokancal.db` | SQLite 数据库路径，首次启动自动建表（空库就是空白看板） |
| `-version` | — | 打印版本、提交、构建时间后退出 |

启动后浏览器打开 `http://<机器IP>:8080`。

## 数据

SQLite 单文件库，默认 `gokancal.db`（相对当前工作目录）。

```sql
meta(k, v)                                        -- seq（ID 序列）、archive_days / warn_hours / warn_days / default_view（设置）、
                                                  -- series_backfill（series_id 迁移标记）
projects(id, name, color, created_at)
tasks(id, project_id, title, descr, status, priority,
      due, due_time, repeat_rule, series_id, created_at, done_at, rolled)
索引：project_id / due / status / series_id
```

- `id` 形如 `t105`、`p3`，由 `meta.seq` 单调分配（项目与任务共用一个序列），可读、便于排障。
- `repeat_rule` 存循环规则的 JSON。规则是整体读写的，拆表反而要三次联表。
- 完成循环任务时「更新原卡 + 插入下一张」在**同一个事务**里，不会只成一半。
- WAL + `synchronous=NORMAL` + `busy_timeout=5s`，连接数锁成 1（SQLite 单写者，彻底不报 `SQLITE_BUSY`）。
- 备份：停服拷 `gokancal.db`；不停服用 `sqlite3 gokancal.db ".backup gokancal.bak"`。运行时多出 `-wal` / `-shm` 属正常。
- 重置为空白：删掉 `gokancal.db*` 重启。

**一个进程一个库**，不要多开指向同一个文件。

## 部署

### OpenWrt / IPQ4019

```sh
# 1. 文件（放到外置 TF/SD 卡，减少 NAND 擦写）
ssh root@<路由器> 'mkdir -p /mnt/mmcblk0p1/gokancal/data'
scp dist/gokancal-linux-armv7 root@<路由器>:/mnt/mmcblk0p1/gokancal/
ssh root@<路由器> 'chmod +x /mnt/mmcblk0p1/gokancal/gokancal-linux-armv7'

# 2. 开机自启（脚本里已带 boot 延迟，等挂载点就绪）
scp deploy/gokancal.init root@<路由器>:/etc/init.d/gokancal
ssh root@<路由器> 'chmod +x /etc/init.d/gokancal && /etc/init.d/gokancal enable && /etc/init.d/gokancal start'

# 3. 浏览器打开 http://<路由器IP>:5001
```

默认端口 **5001**、数据库 `/mnt/mmcblk0p1/gokancal/data/gokancal.db`，都在 `deploy/gokancal.init`
开头的四个变量里（`DIR` / `PROG` / `DATA` / `ADDR`）。装在 NAND 或 `/opt` 时改这几个变量即可；
用 `logread -e gokancal` 看日志。

### Linux（systemd）

```ini
[Unit]
Description=GoKanCal
After=network.target

[Service]
WorkingDirectory=/opt/gokancal
ExecStart=/opt/gokancal/gokancal -addr :8080 -db /opt/gokancal/data/gokancal.db
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```

```bash
systemctl daemon-reload && systemctl enable --now gokancal
```

### Windows

双击 exe 即可（控制台窗口关掉就停）。要开机自启可用任务计划程序，或 `nssm install GoKanCal gokancal.exe` 装成服务。

## 接口

写操作一律返回**全量快照**，前端拿到就整体重绘，不做增量合并。
| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/state` | 全量 `{projects, tasks, seq}` |
| GET | `/api/version` | `{version, commit, buildAt}`，底部状态栏用 |
| GET | `/api/export` | 导出。`?format=json`（默认）全量备份；`?format=csv` 任务表，带 BOM，Excel 直开不乱码 |
| GET | `/api/backup` | 下载整库快照（`VACUUM INTO`，已合并 WAL），可直接拷走或日后恢复 |
| POST | `/api/restore` | 请求体为 `.db` 二进制，整库替换。校验不是本系统的库会被 400 拒绝，旧库不受影响 |
| POST | `/api/projects` | 新建项目 `{name, color}` |
| PUT | `/api/projects/{id}` | 改名 / 改色（传空字符串表示该字段不变） |
| POST | `/api/tasks` | 新建任务 |
| PUT | `/api/tasks/{id}` | 更新任务（**全量覆盖**）；状态变 `done` 时按规则生成下一次 |
| DELETE | `/api/tasks/{id}` | 删除单条任务（进回收站） |
| DELETE | `/api/series/{seriesId}` | 删掉同一循环的全部历次记录（进回收站） |
| DELETE | `/api/projects/{id}` | 删除项目，其下任务一并进回收站 |
| POST | `/api/trash/{task\|project}/{id}` | 从回收站恢复（恢复项目会连带恢复它的任务） |
| DELETE | `/api/trash/{task\|project}/{id}` | 从回收站彻底删除该项 |
| DELETE | `/api/trash` | 清空回收站（不可恢复） |
| PUT | `/api/settings` | 改配置，字段可只传要改的：`archiveDays`（0–3650，`0`=不归档）、`warnHours`（1–720）、`warnDays`（1–60）、`defaultView`（`list`/`calendar`） |

错误统一 `{"error":"中文说明"}`：400 参数问题 / 404 记录不存在 / 405 方法不支持。

`PUT /api/tasks/{id}` 可能多返回：

```json
{ "projects": [...], "tasks": [...], "seq": 42,
  "spawned": { "due": "2026-12-09", "dueTime": "09:00", "title": "巡检网关在线状态" } }
```

## MCP（给 AI agent 用）

桥接文件**内嵌在二进制里**，服务端自己分发，agent 就地取到与服务端同版本的那份
（不用去 GitHub 下载——内网常常拿不到 release 资产）。顶栏「关于」面板里有一条**可直接复制的提示词**，
把它粘给 AI 就行。

| 路径 | 说明 |
|---|---|
| `/mcp/gokancal_mcp.py` | 桥接源码，明文，存到哪都行 |
| `/mcp/README.md` | 工具清单与版本口径 |
| `/mcp/info.json` | 版本、文件大小、SHA256 |
| `/mcp/gokancal-mcp.tar.gz` | 两个文件打个包（运行时现压） |

```bash
curl -O http://<主机>:<端口>/mcp/gokancal_mcp.py
GOKANCAL_URL=http://<主机>:<端口> python gokancal_mcp.py
```

**版本是硬对齐的**：两端「主.次」不一致时，除 `server_info` 外的调用会被直接拒绝并提示该升哪一侧；
补丁位不同（1.3.0 ↔ 1.3.1）放行。升级服务端后记得重新取一次桥接文件。

## 循环规则

存在任务的 `repeat` 字段：

```json
{"freq": "weekly", "every": 2, "weekdays": [1, 3, 5], "until": "2026-12-31"}
```

| 字段 | 说明 |
|---|---|
| `freq` | `none` / `daily` / `weekly` / `monthly` / `yearly` |
| `every` | 每 N 天 / 周 / 月 / 年 |
| `weekdays` | 1=周一 … 7=周日，仅 `weekly`；多于一个时按周内轮转（此时忽略 `every`） |
| `until` | 结束日期（含当天），空 = 一直重复 |

行为要点：

- **从起始日期往后推，不回溯**：填 12/11 每周五 → 12/11、12/18、12/25…；逾期 3 天的每日任务，下一次排明天而不是昨天。
- **月末夹取**：31 号的任务遇小月落到 28/29 号，不溢出到下月。
- **不重复生成**：已完成记录带 `rolled` 标记，取消勾选再勾回也不会再生成一次。
- 超过 `until` 不再生成，日历上的预排也停在这里。

**一次和整串**：库里每条任务都是独立记录，没有父子指针；同一循环的历次靠 `series_id` 归组
（首次创建时分配 `s<任务号>`，生成下一次时整行复制带走）。所以「删除」只删当前这张，
详情弹窗里另有「删除整串 N」，一次清掉同组所有历次——链断了也看得出来、删得干净。
老库升级时会按「项目 + 标题 + 规则」把历史循环任务归并成组，只跑一次。

## 前端

`web/index.html` 单文件，无构建、无框架、无 CDN 依赖，浏览器直跑。

- 服务端是唯一真源：任何写操作拿到快照后整体重绘。
- 渲染按区块拆分：`renderBoard` / `renderCalendar` / `renderSidebar` / `render`。
- 列表与日历一律事件委托，不给每个节点绑 listener。
- 每分钟重算一次紧急度着色（弹窗打开或输入框聚焦时跳过，不打断输入）；切回标签页时拉一次快照。

改前端后建议做两件事：抽出 `<script>` 过 `node --check`，以及用无头浏览器截图看一眼布局。

## 已知限制

- 无鉴权、无 HTTPS：定位是**局域网自用**。要暴露到公网，前面套 Nginx + Basic Auth 或加 token 校验。
- 循环只支持「到某天结束」，不支持「共 N 次」。
- 无手动排序（看板列内按截止日期/优先级自动排）。
- 日历不能拖拽改期；触屏不能拖拽换列（HTML5 drag 在移动端无效）。
- 多端并发是「后写覆盖」，没有冲突合并。
- 归档只有一条全局规则（按完成日期算），不能按项目分别设置，也不能手动把某条任务排除在归档外。
- 设置是全局的，没有"按项目覆盖"；改完立即对所有设备生效。
- 导出只有出、没有入：JSON 能完整还原字段，但还没有导入功能；要恢复只能拷 `gokancal.db`。
- 已完成列的「更早」展开状态只记在内存，刷新或切视图后回到收起；折叠状态没有按项目分别记忆。
- 自绘日期/时间浮层没有键盘导航（Tab/方向键选择），目前只能鼠标点选。

具体约束、评审清单与技术债见 [`AGENTS.md`](./AGENTS.md)；各版本改了什么见 [`CHANGELOG.md`](./CHANGELOG.md)。

## 许可证

[MIT](./LICENSE) © 2026 loginux
