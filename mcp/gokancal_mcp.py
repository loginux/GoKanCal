#!/usr/bin/env python3
"""GoKanCal MCP 桥接进程。

把 GoKanCal 的 HTTP API 包装成 MCP (Model Context Protocol) 工具，让 AI agent
能直接增删改查任务与项目。零第三方依赖，只用 Python 标准库，走 stdio JSON-RPC。

协议：MCP 的 stdio 传输，行分隔 JSON-RPC 2.0。这里手写最小实现，
不依赖 `mcp` SDK（那套要装包、还带一堆依赖，得不偿失）。

用法：
  python mcp/gokancal_mcp.py
环境变量（三种配法，优先级从高到低）：
  1. GOKANCAL_URL    完整地址，如 http://192.168.1.5:9090
  2. GOKANCAL_HOST + GOKANCAL_PORT   分开指定 IP 与端口
  3. 都不设：默认 http://127.0.0.1:8080
"""

import json
import os
import sys
import time
import urllib.request
import urllib.error

# Windows 上 Python 的标准流默认按 ANSI 代码页（中文环境是 cp936/GBK）编解码，
# 而 MCP 走的是 UTF-8 的 JSON-RPC。不显式指定的话，客户端发来的「部门」（UTF-8）
# 会被当 GBK 解成「閮ㄩ棬」再原样存进库——界面上就是一串乱码。
# 三路都压成 UTF-8；errors=replace 保证遇到脏字节时降级而不是让桥接崩掉。
for _stream in (sys.stdin, sys.stdout, sys.stderr):
    try:
        _stream.reconfigure(encoding="utf-8", errors="replace")
    except (AttributeError, OSError, ValueError):  # 老版本 Python 或非文本流
        pass

SERVER_NAME = "gokancal"
# 与主程序版本对齐；改主程序版本时这里要一起改（CI 的 Release 会把两者一起打包）
SERVER_VERSION = "1.3.2"
# 兼容口径：只比「主.次」，补丁位不同不算不兼容（1.2.0 ↔ 1.2.1 允许）
COMPAT_LEVEL = 2


def _resolve_base():
    url = os.environ.get("GOKANCAL_URL", "").strip()
    if url:
        return url.rstrip("/")
    host = os.environ.get("GOKANCAL_HOST", "").strip() or "127.0.0.1"
    port = os.environ.get("GOKANCAL_PORT", "").strip() or "8080"
    return "http://%s:%s" % (host, port)


BASE_URL = _resolve_base()

# 业务枚举，写进工具描述里，LLM 靠它们传对值
STATUS = ["todo", "doing", "paused", "done"]
STATUS_TEXT = {"todo": "待办", "doing": "进行中", "paused": "挂起", "done": "已完成"}
PRIORITY = ["high", "mid", "low"]
PRIORITY_TEXT = {"high": "高", "mid": "中", "low": "低"}
FREQ = ["none", "daily", "weekly", "monthly", "yearly"]


# ---------- HTTP 转发 ----------

def api(method, path, body=None):
    """调 GoKanCal 的 /api/*，返回解析后的 JSON。失败抛 RuntimeError(中文)。"""
    url = BASE_URL + "/api" + path
    data = None
    headers = {}
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            raw = resp.read().decode("utf-8")
            return json.loads(raw) if raw.strip() else {}
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", "replace")
        try:
            msg = json.loads(raw).get("error", "HTTP %d" % e.code)
        except Exception:
            msg = "HTTP %d" % e.code
        raise RuntimeError(msg)
    except urllib.error.URLError as e:
        raise RuntimeError("连不上 GoKanCal 服务（%s）：%s" % (BASE_URL, e.reason))


# ---------- 版本对齐 ----------
#
# 为什么要有这层：MCP 只是把 HTTP 接口包一层，接口是随主程序走的。
# 两边版本错开时，调到的可能是尚不存在的路径（例如 1.0.x 没有 /api/trash/*），
# 表现成 404 或"记录不存在"，看起来像数据问题而不是版本问题，很难排查。

_ver_cache = {"at": 0.0, "info": None}


def _numver(s):
    """'1.2.0' -> (1,2,0)；非法片段按 0 处理，永不抛异常（版本串不该让进程挂掉）。"""
    out = []
    for part in (s or "").split(".")[:3]:
        try:
            out.append(int(part))
        except ValueError:
            out.append(0)
    while len(out) < 3:
        out.append(0)
    return tuple(out)


def server_version(cache_sec=60):
    """探测服务端 /api/version。默认缓存 60 秒，避免每次工具调用都多一次网络往返。"""
    now = time.time()
    if _ver_cache["info"] is not None and now - _ver_cache["at"] < cache_sec:
        return _ver_cache["info"]
    info = api("GET", "/version")
    _ver_cache["info"] = info
    _ver_cache["at"] = now
    return info


def version_gate():
    """版本不一致就抛 RuntimeError，调用方据此拒绝本次工具调用。

    只比主.次：补丁位（修 bug）不改变接口形状，没必要为此拒绝服务。
    """
    info = server_version()
    sv = info.get("version") or ""
    mine, theirs = _numver(SERVER_VERSION)[:COMPAT_LEVEL], _numver(sv)[:COMPAT_LEVEL]
    if mine == theirs:
        return info
    if theirs < mine:
        hint = "服务端过旧，请先升级 GoKanCal 服务端。"
    else:
        hint = ("MCP 桥接过旧，请更新本机的 gokancal_mcp.py：\n"
                "  %s/mcp/gokancal_mcp.py\n"
                "（服务端已把配套的桥接文件内嵌，取下来覆盖本地文件后重启 MCP 客户端即可；"
                "版本与大小见 %s/mcp/info.json）" % (BASE_URL, BASE_URL))
    raise RuntimeError(
        "版本不匹配：MCP %s ↔ 服务端 %s，本次调用已拒绝。%s"
        % (SERVER_VERSION, sv or "未知", hint))


# ---------- 工具定义 ----------

TOOLS = [
    {
        "name": "server_info",
        "description": "读 MCP 与服务端的版本并判断是否兼容。排查问题先调这个："
                       "compatible=false 时说明两端主.次版本不一致，其余工具都会被拒绝。",
        "inputSchema": {"type": "object", "properties": {}},
    },
    {
        "name": "list_tasks",
        "description": "列出 GoKanCal 任务。可按项目、状态、关键词过滤，也可只返回未归档的当前任务。"
                       "返回数组，每项含 id、标题、状态、优先级、截止日/时间、所属项目名、是否循环。"
                       "这是操作前的默认入口：先看现状再增删改。",
        "inputSchema": {
            "type": "object",
            "properties": {
                "projectId": {"type": "string", "description": "项目 ID（如 p101）。不传=全部项目"},
                "status": {"type": "string", "enum": STATUS,
                           "description": "状态过滤。todo=待办 doing=进行中 paused=挂起 done=已完成"},
                "keyword": {"type": "string", "description": "标题/描述里的关键词，模糊匹配"},
            },
        },
    },
    {
        "name": "list_projects",
        "description": "列出所有项目，返回 id 与名称。创建/改任务前通常要先拿到项目 id。",
        "inputSchema": {"type": "object", "properties": {}},
    },
    {
        "name": "create_task",
        "description": "新建一个任务。title 必填。status 默认 todo；priority 默认 mid。"
                       "due 格式 YYYY-MM-DD，dueTime 格式 HH:MM，都可留空。"
                       "repeat 是循环规则对象，freq 取值 none/daily/weekly/monthly/yearly；"
                       "weekly 可给 weekdays（1=周一..7=周日），monthly/yearly 用 every 表示每 N 月/年。",
        "inputSchema": {
            "type": "object",
            "required": ["title", "projectId"],
            "properties": {
                "title": {"type": "string", "description": "任务标题"},
                "projectId": {"type": "string", "description": "所属项目 ID"},
                "status": {"type": "string", "enum": STATUS},
                "priority": {"type": "string", "enum": PRIORITY},
                "due": {"type": "string", "description": "截止日期 YYYY-MM-DD"},
                "dueTime": {"type": "string", "description": "截止时间 HH:MM"},
                "desc": {"type": "string", "description": "描述"},
                "repeat": {
                    "type": "object",
                    "properties": {
                        "freq": {"type": "string", "enum": FREQ},
                        "every": {"type": "integer", "description": "每 N 天/周/月/年"},
                        "weekdays": {"type": "array", "items": {"type": "integer"},
                                     "description": "仅 weekly 有效，1=周一..7=周日"},
                        "until": {"type": "string", "description": "结束日期 YYYY-MM-DD，空=不限"},
                    },
                },
            },
        },
    },
    {
        "name": "update_task",
        "description": "全量更新一个任务（不是补丁）。必须回传 title/projectId/status/priority/"
                       "due/dueTime/desc/repeat 全部字段，漏传会被置空。"
                       "把 status 改成 done 会「完成任务」；循环任务完成会自动生成下一次。",
        "inputSchema": {
            "type": "object",
            "required": ["id", "title", "projectId"],
            "properties": {
                "id": {"type": "string", "description": "任务 ID（如 t105）"},
                "title": {"type": "string"},
                "projectId": {"type": "string"},
                "status": {"type": "string", "enum": STATUS},
                "priority": {"type": "string", "enum": PRIORITY},
                "due": {"type": "string", "description": "YYYY-MM-DD"},
                "dueTime": {"type": "string", "description": "HH:MM"},
                "desc": {"type": "string"},
                "repeat": {"type": "object", "description": "循环规则，同 create_task"},
            },
        },
    },
    {
        "name": "delete_task",
        "description": "把任务移入回收站（软删除）。之后可用 restore_task 恢复；"
                       "只有用户在界面上「彻底删除」才会真正销毁。",
        "inputSchema": {
            "type": "object",
            "required": ["id"],
            "properties": {"id": {"type": "string", "description": "任务 ID"}},
        },
    },
    {
        "name": "list_trash",
        "description": "查看回收站内容（已软删除、仍可恢复的项目与任务）。",
        "inputSchema": {"type": "object", "properties": {}},
    },
    {
        "name": "restore_task",
        "description": "把任务从回收站恢复。若它所属的项目也在回收站，项目会被一并恢复。",
        "inputSchema": {
            "type": "object",
            "required": ["id"],
            "properties": {"id": {"type": "string", "description": "任务 ID"}},
        },
    },
    {
        "name": "delete_project",
        "description": "删除项目（软删除）：项目与它下面的任务一起进回收站，可用 restore_project 恢复。",
        "inputSchema": {
            "type": "object",
            "required": ["id"],
            "properties": {"id": {"type": "string", "description": "项目 ID"}},
        },
    },
    {
        "name": "restore_project",
        "description": "从回收站恢复项目，并把它下面被一起删掉的任务全部恢复。",
        "inputSchema": {
            "type": "object",
            "required": ["id"],
            "properties": {"id": {"type": "string", "description": "项目 ID"}},
        },
    },
    {
        "name": "create_project",
        "description": "新建项目。name 必填；color 是 #RRGGBB 十六进制色，不传用默认灰。",
        "inputSchema": {
            "type": "object",
            "required": ["name"],
            "properties": {
                "name": {"type": "string", "description": "项目名称"},
                "color": {"type": "string", "description": "#RRGGBB"},
            },
        },
    },
    {
        "name": "update_project",
        "description": "改名或改项目颜色。name/color 传空字符串表示不改该项。",
        "inputSchema": {
            "type": "object",
            "required": ["id"],
            "properties": {
                "id": {"type": "string"},
                "name": {"type": "string"},
                "color": {"type": "string"},
            },
        },
    },
    {
        "name": "get_settings",
        "description": "读取归档天数、紧急度阈值、默认视图等设置。",
        "inputSchema": {"type": "object", "properties": {}},
    },
]


# ---------- 工具实现 ----------

def call_list_tasks(args):
    snap = api("GET", "/state")
    proj = {p["id"]: p["name"] for p in snap.get("projects", [])}
    out = []
    for t in snap.get("tasks", []):
        if args.get("projectId") and t.get("projectId") != args["projectId"]:
            continue
        if args.get("status") and t.get("status") != args["status"]:
            continue
        kw = (args.get("keyword") or "").strip().lower()
        if kw:
            hay = ((t.get("title") or "") + " " + (t.get("desc") or "")).lower()
            if kw not in hay:
                continue
        rep = t.get("repeat") or {}
        out.append({
            "id": t.get("id"),
            "title": t.get("title"),
            "status": t.get("status"),
            "statusText": STATUS_TEXT.get(t.get("status"), t.get("status")),
            "priority": t.get("priority"),
            "priorityText": PRIORITY_TEXT.get(t.get("priority"), t.get("priority")),
            "due": t.get("due"),
            "dueTime": t.get("dueTime"),
            "projectId": t.get("projectId"),
            "projectName": proj.get(t.get("projectId"), "未分类"),
            "repeating": (rep.get("freq") or "none") not in ("", "none"),
            "doneAt": t.get("doneAt"),
        })
    return out


def call_list_projects(args):
    snap = api("GET", "/state")
    return [{"id": p["id"], "name": p["name"], "color": p["color"]}
            for p in snap.get("projects", [])]


def _repeat(args):
    r = args.get("repeat") or {}
    return {
        "freq": r.get("freq") or "none",
        "every": int(r.get("every") or 1),
        "weekdays": r.get("weekdays") or [],
        "until": r.get("until") or "",
    }


def call_create_task(args):
    body = {
        "projectId": args["projectId"],
        "title": args["title"],
        "desc": args.get("desc") or "",
        "status": args.get("status") or "todo",
        "priority": args.get("priority") or "mid",
        "due": args.get("due") or "",
        "dueTime": args.get("dueTime") or "",
        "repeat": _repeat(args),
    }
    snap = api("POST", "/tasks", body)
    # 找到刚建的那条，回 id 方便后续操作
    created = None
    for t in snap.get("tasks", []):
        if t.get("title") == args["title"] and not created:
            created = t
    return {"ok": True, "task": created}


def call_update_task(args):
    body = {
        "projectId": args["projectId"],
        "title": args["title"],
        "desc": args.get("desc") or "",
        "status": args.get("status") or "todo",
        "priority": args.get("priority") or "mid",
        "due": args.get("due") or "",
        "dueTime": args.get("dueTime") or "",
        "repeat": _repeat(args),
    }
    snap = api("PUT", "/tasks/" + args["id"], body)
    spawned = snap.get("spawned")
    return {"ok": True, "spawned": spawned}


def call_delete_task(args):
    api("DELETE", "/tasks/" + args["id"])
    return {"ok": True, "movedTo": "trash"}


def call_list_trash(args):
    snap = api("GET", "/state")
    tr = snap.get("trash") or {}
    proj = {p["id"]: p["name"] for p in snap.get("projects", [])}
    for p in tr.get("projects", []):
        proj[p["id"]] = p["name"]
    projects = [{"id": p["id"], "name": p["name"], "deletedAt": p.get("deletedAt")}
                for p in tr.get("projects", [])]
    tasks = [{
        "id": t["id"],
        "title": t["title"],
        "project": proj.get(t["projectId"], ""),
        "status": t.get("status"),
        "due": t.get("due") or "",
        "deletedAt": t.get("deletedAt"),
    } for t in tr.get("tasks", [])]
    return {"projects": projects, "tasks": tasks,
            "count": len(projects) + len(tasks)}


def call_restore_task(args):
    api("POST", "/trash/task/" + args["id"])
    return {"ok": True}


def call_delete_project(args):
    api("DELETE", "/projects/" + args["id"])
    return {"ok": True, "movedTo": "trash"}


def call_restore_project(args):
    api("POST", "/trash/project/" + args["id"])
    return {"ok": True}


def call_create_project(args):
    body = {"name": args["name"], "color": args.get("color") or ""}
    snap = api("POST", "/projects", body)
    created = None
    for p in snap.get("projects", []):
        if p.get("name") == args["name"] and not created:
            created = p
    return {"ok": True, "project": created}


def call_update_project(args):
    body = {"name": args.get("name") or "", "color": args.get("color") or ""}
    api("PUT", "/projects/" + args["id"], body)
    return {"ok": True}


def call_get_settings(args):
    snap = api("GET", "/state")
    return {
        "archiveDays": snap.get("archiveDays"),
        "warnHours": snap.get("warnHours"),
        "warnDays": snap.get("warnDays"),
        "defaultView": snap.get("defaultView"),
    }


def call_server_info(args):
    """版本自检。它自己不受版本门禁限制——否则版本不一致时连诊断都做不了。"""
    out = {"mcpVersion": SERVER_VERSION, "serverUrl": BASE_URL, "compatible": False,
           "updateUrl": BASE_URL + "/mcp/gokancal_mcp.py",
           "docsUrl": BASE_URL + "/mcp/README.md",
           "infoUrl": BASE_URL + "/mcp/info.json"}
    try:
        info = server_version(cache_sec=0)  # 单独问一次要的是当下状态，不吃缓存
        sv = info.get("version") or ""
        out.update({
            "serverVersion": sv,
            "serverCommit": info.get("commit") or "",
            "serverBuildAt": info.get("buildAt") or "",
            "compatible": _numver(sv)[:COMPAT_LEVEL] == _numver(SERVER_VERSION)[:COMPAT_LEVEL],
        })
        if not out["compatible"]:
            out["hint"] = ("主.次版本不一致：除本工具外的调用都会被拒绝。"
                           "请提示用户用 updateUrl 下载配套的 gokancal_mcp.py 覆盖本地文件，"
                           "再重启 MCP 客户端。")
    except RuntimeError as e:
        out["error"] = str(e)
        out["hint"] = "连不上服务端，先确认进程与地址是否正确"
    return out


TOOL_IMPL = {
    "server_info": call_server_info,
    "list_tasks": call_list_tasks,
    "list_projects": call_list_projects,
    "create_task": call_create_task,
    "update_task": call_update_task,
    "delete_task": call_delete_task,
    "list_trash": call_list_trash,
    "restore_task": call_restore_task,
    "delete_project": call_delete_project,
    "restore_project": call_restore_project,
    "create_project": call_create_project,
    "update_project": call_update_project,
    "get_settings": call_get_settings,
}


# ---------- 最小 stdio JSON-RPC ----------

def _send(obj):
    # ensure_ascii=True：出站一律 \uXXXX 转义，成为纯 ASCII，
    # 对端即使按别的编码解也不会把中文读坏（stdin 那边已经处理过入站）
    sys.stdout.write(json.dumps(obj, ensure_ascii=True) + "\n")
    sys.stdout.flush()


def _err(req_id, code, message):
    _send({"jsonrpc": "2.0", "id": req_id, "error": {"code": code, "message": message}})


def handle(msg):
    req_id = msg.get("id")
    method = msg.get("method")
    params = msg.get("params") or {}

    if method == "initialize":
        _send({
            "jsonrpc": "2.0", "id": req_id, "result": {
                "protocolVersion": params.get("protocolVersion", "2024-11-05"),
                "capabilities": {"tools": {}},
                "serverInfo": {"name": SERVER_NAME, "version": SERVER_VERSION},
            }
        })
    elif method == "notifications/initialized":
        pass  # 通知，无需响应
    elif method == "ping":
        _send({"jsonrpc": "2.0", "id": req_id, "result": {}})
    elif method == "tools/list":
        _send({"jsonrpc": "2.0", "id": req_id, "result": {"tools": TOOLS}})
    elif method == "tools/call":
        name = params.get("name")
        args = params.get("arguments") or {}
        impl = TOOL_IMPL.get(name)
        if not impl:
            _err(req_id, -32602, "未知工具：" + name)
            return
        try:
            # 版本门禁：除 server_info 之外，调用前先确认两端「主.次」一致。
            # 不一致就直接拒绝，别让它变成一堆看不懂的 404。
            if name != "server_info":
                version_gate()
            result = impl(args)
            # MCP 要求 text 内容块
            _send({"jsonrpc": "2.0", "id": req_id,
                   "result": {"content": [{"type": "text",
                                           "text": json.dumps(result, ensure_ascii=False, indent=2)}]}})
        except RuntimeError as e:
            _send({"jsonrpc": "2.0", "id": req_id,
                   "result": {"content": [{"type": "text", "text": "错误：" + str(e)}], "isError": True}})
        except Exception as e:
            _err(req_id, -32603, "内部错误：" + str(e))
    else:
        _err(req_id, -32601, "不支持的方法：" + method)


def main():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            msg = json.loads(line)
        except json.JSONDecodeError:
            continue
        handle(msg)


if __name__ == "__main__":
    main()
