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

## 手动测试

```bash
printf '%s\n%s\n%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}' \
  | GOKANCAL_URL=http://127.0.0.1:8080 python mcp/gokancal_mcp.py
```
