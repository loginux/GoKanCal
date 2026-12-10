# GoKanCal MCP 桥接

把 GoKanCal 的 HTTP API 包装成 MCP 工具，让 AI agent（WorkBuddy / Claude 等）
能直接增删改查任务与项目。

## 特点

- **零第三方依赖**：只用 Python 标准库（`json` / `sys` / `urllib`），不装 `mcp` SDK。
- **纯 stdio JSON-RPC**：手写 MCP 协议最小实现（`initialize` / `tools/list` / `tools/call`）。
- **不动 GoKanCal 本体**：旁挂进程，内部转发到 `GOKANCAL_URL/api/*`，不碰 H1/H2/H9 硬约束。

## 配置

在 MCP 客户端的配置里加（以 WorkBuddy 的 `~/.workbuddy/mcp.json` 为例）：

```json
"gokancal": {
  "command": "python3",
  "args": ["/path/to/gokancal/mcp/gokancal_mcp.py"],
  "env": { "GOKANCAL_HOST": "127.0.0.1", "GOKANCAL_PORT": "8080" }
}
```

连接地址三种配法（优先级从高到低）：

1. `GOKANCAL_URL` — 完整地址，如 `http://192.168.1.5:9090`
2. `GOKANCAL_HOST` + `GOKANCAL_PORT` — 分开指定 IP 与端口
3. 都不设 — 默认 `http://127.0.0.1:8080`

对应主程序的 `-addr`（监听 IP:端口）与 `-db`（数据库路径）参数。

## 工具清单

| 工具 | 说明 |
|---|---|
| `server_info` | 读 MCP 与服务端版本，判断是否兼容（**排查问题先调这个**） |
| `list_tasks` | 列任务，可按项目/状态/关键词过滤 |
| `list_projects` | 列项目 |
| `create_task` | 建任务 |
| `update_task` | 全量更新（含「标完成」，循环会自动生成下一次） |
| `delete_task` | 把任务移入回收站（软删除，可恢复） |
| `list_trash` | 查看回收站 |
| `restore_task` | 从回收站恢复任务 |
| `delete_project` | 删项目（项目与其下任务一起进回收站） |
| `restore_project` | 从回收站恢复项目及其任务 |
| `create_project` | 建项目 |
| `update_project` | 改名/改色 |
| `get_settings` | 读设置 |

> **故意不提供「彻底删除」和「清空回收站」**：这两个操作不可逆，不该交给 agent 调用。
> 要清空回收站请在界面里操作（设置面板或回收站视图），让用户自己确认。

## 版本对齐

MCP 只是把 HTTP 接口包一层，接口随主程序走。两边版本错开时，调到的可能是**尚不存在**的路径
（例如 1.0.x 没有 `/api/trash/*`），表现成 404 或"记录不存在"，看起来像数据问题而不是版本问题。

因此每次 `tools/call` 前会先探一次 `GET /api/version`（缓存 60 秒），然后：

| 情况 | 行为 |
|---|---|
| 主.次一致（如 1.3.0 ↔ 1.3.1） | 放行 |
| 服务端更旧（如 1.2.0 ↔ MCP 1.3.0） | **拒绝**，提示先升级服务端 |
| 服务端更新（如 1.4.0 ↔ MCP 1.3.0） | **拒绝**，提示更新 MCP 桥接文件 |

`server_info` **不受门禁限制**，版本不一致时也能调用——否则连诊断都做不了。
补丁位（第三段）不同不算不兼容：修 bug 不会改变接口形状，没必要为此让 agent 停摆。

`SERVER_VERSION` 必须与主程序版本保持一致，改主程序版本时顺手改它。

## 手动测试

```bash
printf '%s\n%s\n%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}' \
  | GOKANCAL_URL=http://127.0.0.1:8080 python mcp/gokancal_mcp.py
```
