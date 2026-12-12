#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
Mock Server 全量接口验收脚本。

用法：
  1) 构建并启动一个隔离实例（勿使用默认 8080，避免污染用户数据）：
       go build -o %TEMP%\\mock-audit-server.exe .
       %TEMP%\\mock-audit-server.exe -addr 127.0.0.1:18080 -db %TEMP%\\mock-audit\\audit.db
  2) 运行：
       python docs/reports/tools/api_full_test.py
  可选环境变量：
       MOCK_BASE   默认 http://127.0.0.1:18080
       OUT_JSON    默认 docs/reports/2026-10-31/api_test_results.json

脚本只通过公开的 HTTP / WebSocket 接口操作，不读取数据库，不修改仓库代码。
每次运行会创建一个 audit 分组及若干规则；建议在一次性数据库上运行。
"""

import asyncio
import base64
import json
import os
import statistics
import sys
import time
import traceback
from datetime import datetime, timezone

import requests

try:
    import websockets
except Exception:  # pragma: no cover
    websockets = None

BASE = os.environ.get("MOCK_BASE", "http://127.0.0.1:18080").rstrip("/")
ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", ".."))
OUT_JSON = os.environ.get(
    "OUT_JSON", os.path.join(ROOT, "docs", "reports", "2026-10-31", "api_test_results.json")
)

S = requests.Session()
S.trust_env = False

CASES = []
TRACE = []
STATE = {}
STARTED = datetime.now(timezone.utc)


def now_iso():
    return datetime.now(timezone.utc).isoformat(timespec="seconds")


def api(method, path, *, params=None, json_body=None, headers=None, data=None,
        timeout=30, stream=False, allow_redirects=True):
    url = BASE + path
    t0 = time.perf_counter()
    r = S.request(method, url, params=params, json=json_body, headers=headers,
                  data=data, timeout=timeout, stream=stream,
                  allow_redirects=allow_redirects)
    ms = round((time.perf_counter() - t0) * 1000, 1)
    TRACE.append({"method": method, "path": path, "status": r.status_code, "ms": ms})
    return r


def body_preview(r, limit=900):
    try:
        raw = r.content
    except Exception:
        return ""
    if not raw:
        return ""
    try:
        text = raw.decode("utf-8")
    except Exception:
        return f"<binary {len(raw)} bytes>"
    return text[:limit] + ("…" if len(text) > limit else "")


def check(cid, category, name, ok, expected="", actual="", note=""):
    CASES.append({
        "id": cid,
        "category": category,
        "name": name,
        "ok": bool(ok),
        "expected": expected,
        "actual": actual,
        "note": note,
        "at": now_iso(),
    })
    if not ok:
        print(f"  FAIL {cid} {name} | expected={expected} actual={actual}")


def expect(cid, category, name, r, status, note=""):
    ok = r.status_code == status
    check(cid, category, name, ok,
          expected=f"HTTP {status}", actual=f"HTTP {r.status_code}",
          note=(note + " | " if note else "") + body_preview(r, 300))
    return r


def jbody(r):
    try:
        return r.json()
    except Exception:
        return None


def expect_json(cid, category, name, r, status, predicate, note=""):
    expect(cid, category, name, r, status, note)
    b = jbody(r)
    if b is None:
        check(cid + "-json", category, name + "（JSON 可解析）", False,
              "JSON body", "not JSON", body_preview(r, 300))
        return None
    if predicate is not None:
        try:
            ok = bool(predicate(b))
        except Exception as e:
            ok = False
            note += f" predicate error={e}"
        check(cid + "-assert", category, name + "（内容断言）", ok,
              "predicate true", json.dumps(b, ensure_ascii=False)[:700], note)
    return b


def proxy(method, path, **kwargs):
    return api(method, path, **kwargs)


def mk_rule(name, path, *, group_id, mock_method="GET", up_method=None,
            up_base="http://builtin.mock", up_path="/json", up_query=None,
            up_headers=None, mock_query=None, mock_headers=None,
            mock_body=None, up_body=None, mode="normal", cache=True, ttl=0,
            cache_status=None, key_parts=None, fallback=None, priority=200,
            strict_query=False, examples=None, ws=None, sse_replay=None):
    rule = {
        "name": name, "enabled": True, "priority": priority,
        "group_id": group_id, "mode": mode,
        "mock": {
            "method": mock_method, "path": path,
            "query": mock_query or [], "headers": mock_headers or [],
            "body": mock_body or {"mode": "none"},
            "strict_query": strict_query,
        },
        "upstream": {
            "method": up_method or mock_method, "base_url": up_base,
            "path": up_path, "query": up_query or [], "headers": up_headers or [],
            "body": up_body or {"mode": "none"},
            "header_mode": "all", "pass_query": False,
        },
        "cache_enabled": cache, "cache_ttl": ttl,
        "cache_status": cache_status or [], "key_parts": key_parts or [],
    }
    if fallback is not None:
        rule["fallback"] = fallback
    if examples:
        rule["examples"] = examples
    if ws is not None:
        rule["ws"] = ws
    if sse_replay:
        rule["sse_replay"] = sse_replay
    return rule


def create_rule(cid, name, **kwargs):
    payload = mk_rule(name, kwargs.pop("path"), **kwargs)
    r = api("POST", "/admin/api/rules", json_body=payload)
    b = jbody(r)
    ok = r.status_code == 201 and b and b.get("id")
    check(cid, "规则", f"创建规则：{name}", ok,
          "HTTP 201 + id", f"HTTP {r.status_code} " + (b.get("error", "") if isinstance(b, dict) else ""),
          body_preview(r, 300))
    if not ok:
        raise RuntimeError(f"create rule failed: {name}: {r.status_code} {body_preview(r, 500)}")
    STATE.setdefault("rules", {})[name] = b["id"]
    return b


def get_rules():
    r = api("GET", "/admin/api/rules")
    return r, jbody(r) or []


def rule_by_id(rid):
    r, rules = get_rules()
    for x in rules:
        if x.get("id") == rid:
            return x
    return None


def get_entry(hash_):
    return api("GET", f"/admin/api/entries/{hash_}")


# ---------------------------------------------------------------------------
# 1. 静态资源 / 管理端基础
# ---------------------------------------------------------------------------
def test_static():
    cat = "静态与管理端基础"
    r = api("GET", "/admin", allow_redirects=False)
    check("ST01", cat, "GET /admin 重定向到 /admin/",
          r.status_code == 302 and r.headers.get("Location") == "/admin/",
          "302 + Location: /admin/", f"{r.status_code} {r.headers.get('Location')}")

    r = api("GET", "/admin/")
    text = r.text
    expect("ST02", cat, "GET /admin/ 返回管理界面", r, 200)
    check("ST03", cat, "管理界面包含 Vue 挂载点与入口脚本",
          "main.js" in text and "app" in text, "包含 main.js / app",
          text[:300].replace("\n", " "))

    r = api("GET", "/admin/index.html")
    expect("ST04", cat, "GET /admin/index.html", r, 200)

    r = api("GET", "/admin/js/main.js")
    expect("ST05", cat, "GET /admin/js/main.js", r, 200)
    check("ST06", cat, "main.js 为 JavaScript 内容",
          "javascript" in r.headers.get("Content-Type", "").lower(),
          "Content-Type: javascript", r.headers.get("Content-Type", ""))

    r = api("GET", "/admin/js/")
    expect("ST07", cat, "GET /admin/js/ 目录可列举（无鉴权时暴露文件清单）", r, 200,
           "观察项：FileServer 默认目录列表")

    r = api("GET", "/admin/app.js")
    expect("ST08", cat, "GET /admin/app.js 旧版死文件仍被打包", r, 200,
           "观察项：web/app.js 未被 index.html 引用，但仍可访问")

    r = api("GET", "/admin/api/does-not-exist")
    expect("ST09", cat, "未知管理 API 返回 404", r, 404)

    r = api("PATCH", "/admin/api/rules")
    expect("ST10", cat, "错误 HTTP 方法返回 405", r, 405)

    r = api("GET", "/admin/api/groups", headers={"Origin": "https://evil.example"})
    check("ST11", cat, "管理端不返回 CORS 头（防止任意站点读取）",
          "Access-Control-Allow-Origin" not in r.headers,
          "无 Access-Control-Allow-Origin",
          r.headers.get("Access-Control-Allow-Origin", "<absent>"))

    r = api("GET", "/admin/api/stats")
    b = expect_json("ST12", cat, "GET /admin/api/stats", r, 200, lambda x: "rules" in x)
    if b:
        check("ST13", cat, "启动后存在 2 个分组、11 条规则（1 示例 + 10 内置）",
              b.get("groups") == 2 and b.get("rules") == 11,
              "groups=2 rules=11", f"groups={b.get('groups')} rules={b.get('rules')}")


# ---------------------------------------------------------------------------
# 2. 分组 CRUD
# ---------------------------------------------------------------------------
def test_groups():
    cat = "分组 CRUD"
    r = api("GET", "/admin/api/groups")
    groups = expect_json("G01", cat, "列出分组", r, 200, lambda x: len(x) == 2)
    state = {"groups": groups or []}

    r = api("POST", "/admin/api/groups", json_body={
        "name": "验收分组", "slug": "audit", "description": "全量接口验收使用"})
    g = expect_json("G02", cat, "新建分组", r, 201,
                    lambda x: x.get("slug") == "audit" and x.get("id"))
    if not g:
        raise RuntimeError("cannot create audit group")
    STATE["audit_group_id"] = g["id"]
    STATE["audit_group_slug"] = "audit"

    r = api("POST", "/admin/api/groups", json_body={"name": "重复", "slug": "audit"})
    expect("G03", cat, "重复分组标识返回 400", r, 400)

    r = api("POST", "/admin/api/groups", json_body={"name": "非法", "slug": "Bad_Slug"})
    expect("G04", cat, "非法分组标识返回 400", r, 400)

    r = api("PUT", f"/admin/api/groups/{g['id']}", json_body={
        "name": "验收分组（已更新）", "slug": "audit", "description": "更新说明"})
    expect_json("G05", cat, "更新分组", r, 200,
                lambda x: x.get("name") == "验收分组（已更新）")

    r = api("PUT", "/admin/api/groups/not-exist", json_body={
        "name": "x", "slug": "not-exist"})
    expect("G06", cat, "更新不存在分组返回 404", r, 404)

    r = api("POST", "/admin/api/groups", json_body={"name": "临时空分组", "slug": "audit-tmp"})
    gtmp = expect_json("G07", cat, "新建临时空分组", r, 201, lambda x: x.get("id"))
    if gtmp:
        r = api("DELETE", f"/admin/api/groups/{gtmp['id']}")
        expect("G08", cat, "删除空分组", r, 200)
        r = api("DELETE", f"/admin/api/groups/{gtmp['id']}")
        expect("G09", cat, "重复删除分组返回 404", r, 404)

    r = api("DELETE", "/admin/api/groups/not-exist")
    expect("G10", cat, "删除不存在分组返回 404", r, 404)

    r = api("POST", "/admin/api/groups", json_body={"name": "", "slug": "audit-noname"})
    b = expect_json("G11", cat, "分组名为空时以 slug 兜底", r, 201,
                    lambda x: x.get("name") == "audit-noname" and x.get("id"))
    if b:
        api("DELETE", f"/admin/api/groups/{b['id']}")


# ---------------------------------------------------------------------------
# 3. 规则 CRUD / 校验 / 复制
# ---------------------------------------------------------------------------
def test_rules():
    cat = "规则 CRUD 与校验"
    gid = STATE["audit_group_id"]

    r = api("POST", "/admin/api/rules", json_body=mk_rule(
        "无分组", "/no-group", group_id=""))
    expect("R01", cat, "新建规则缺少分组返回 400", r, 400)

    bad = mk_rule("变量不匹配", "/bad/${id}", group_id=gid, up_path="/echo")
    r = api("POST", "/admin/api/rules", json_body=bad)
    expect("R02", cat, "上游未使用捕获变量时创建失败", r, 400)

    r = api("POST", "/admin/api/rules", json_body=mk_rule(
        "GET 带上游 Body", "/bad-body", group_id=gid,
        up_body={"mode": "text", "template": "x"}))
    expect("R03", cat, "上游 GET 配置 Body 时创建失败", r, 400)

    basic = create_rule(
        "R04", "验收 · 变量映射 GET→POST", path="/case/basic/${id}", group_id=gid,
        mock_method="GET", up_method="POST", up_path="/echo",
        up_headers=[{"name": "X-Id", "value": "${id}"}],
        up_body={"mode": "json", "template": '{"id":"${id}"}'},
        cache=False, examples={"id": "42"})

    r = api("POST", "/admin/api/rules/validate", json_body=mk_rule(
        "校验占位", "/case/basic/${id}", group_id=gid,
        up_headers=[{"name": "X-Id", "value": "${id}"}],
        examples={"id": "42"}))
    report = expect_json("R05", cat, "校验规则返回变量映射与预览", r, 200,
                         lambda x: x.get("valid") is True and len(x.get("variables", [])) == 1)
    if report:
        check("R06", cat, "校验结果包含示例请求与上游预览",
              report.get("sample", {}).get("url", "").endswith("/redirect/audit/case/basic/42")
              and report.get("upstream", {}).get("url", "") == "http://builtin.mock/json",
              "示例请求与上游预览存在",
              json.dumps(report, ensure_ascii=False)[:500],
              "示例值 id=42 是否生效取决于 examples；未传 examples 时可能使用占位值")

    r = api("POST", "/admin/api/rules/validate", json_body=mk_rule(
        "校验无分组", "/x", group_id=""))
    expect_json("R07", cat, "校验未选分组返回 valid=false", r, 200,
                lambda x: x.get("valid") is False)

    r = api("POST", "/admin/api/rules/validate", json_body=bad)
    expect_json("R08", cat, "校验变量不匹配返回错误列表", r, 200,
                lambda x: x.get("valid") is False and len(x.get("errors", [])) >= 1)

    r, rules = get_rules()
    check("R09", cat, "规则列表包含新规则并回填校验状态",
          any(x.get("id") == basic["id"] and x.get("valid") is True for x in rules),
          "basic 规则 valid=true",
          next((f"valid={x.get('valid')} errors={x.get('validation_errors')}" for x in rules if x.get("id") == basic["id"]), "missing"))

    # 更新
    cur = rule_by_id(basic["id"])
    payload = dict(cur)
    payload["name"] = "验收 · 变量映射 GET→POST（已更新）"
    payload["priority"] = 201
    r = api("PUT", f"/admin/api/rules/{basic['id']}", json_body=payload)
    expect_json("R10", cat, "更新规则", r, 200,
                lambda x: x.get("name").endswith("（已更新）") and x.get("priority") == 201)
    payload["name"] = "验收 · 变量映射 GET→POST"
    payload["priority"] = 200
    api("PUT", f"/admin/api/rules/{basic['id']}", json_body=payload)

    r = api("PUT", "/admin/api/rules/not-exist", json_body=mk_rule(
        "不存在", "/x", group_id=gid))
    expect("R11", cat, "更新不存在规则返回 404", r, 404)

    # 内置规则不可删除
    _, rules = get_rules()
    builtin = next(x for x in rules if x.get("builtin"))
    r = api("DELETE", f"/admin/api/rules/{builtin['id']}")
    expect("R12", cat, "删除内置规则返回 400", r, 400)

    # 复制
    r = api("POST", f"/admin/api/rules/{basic['id']}/duplicate", json_body={})
    dup = expect_json("R13", cat, "默认复制规则（名称追加「副本」）", r, 201,
                      lambda x: x.get("name", "").endswith("副本") and x.get("id") != basic["id"])
    if dup:
        STATE["dup_rule_id"] = dup["id"]
        check("R14", cat, "复制规则不复制缓存统计",
              dup.get("entry_count", 0) == 0 and dup.get("builtin") is not True,
              "entry_count=0 builtin 非 true",
              f"entry_count={dup.get('entry_count')} builtin={dup.get('builtin')}")

    r = api("POST", f"/admin/api/rules/{basic['id']}/duplicate",
            json_body={"upstream_url": "http://builtin.mock/echo"})
    expect("R15", cat, "副本上游 URL 与源规则相同返回 400", r, 400)

    r = api("POST", f"/admin/api/rules/{basic['id']}/duplicate",
            json_body={"name": "验收 · 改上游副本",
                       "upstream_url": "http://builtin.mock/text"})
    d2 = expect_json("R16", cat, "复制规则并覆盖上游 URL", r, 201,
                     lambda x: x.get("name") == "验收 · 改上游副本")
    if d2:
        check("R17", cat, "副本上游 URL 已覆盖",
              "builtin.mock/text" in (d2.get("target_url") or ""),
              "target_url 包含 builtin.mock/text", d2.get("target_url", ""))
        api("DELETE", f"/admin/api/rules/{d2['id']}")

    # 删除普通规则
    if STATE.get("dup_rule_id"):
        r = api("DELETE", f"/admin/api/rules/{STATE['dup_rule_id']}")
        expect("R18", cat, "删除普通规则", r, 200)
    r = api("DELETE", "/admin/api/rules/not-exist")
    expect("R19", cat, "删除不存在规则返回 404", r, 404)

    # 停用/启用内置规则
    before = rule_by_id(builtin["id"])
    if before:
        p = dict(before)
        p["enabled"] = False
        r = api("PUT", f"/admin/api/rules/{builtin['id']}", json_body=p)
        expect("R20", cat, "内置规则允许停用", r, 200)
        p["enabled"] = True
        r = api("PUT", f"/admin/api/rules/{builtin['id']}", json_body=p)
        expect("R21", cat, "内置规则重新启用", r, 200)


# ---------------------------------------------------------------------------
# 4. 内置代理接口
# ---------------------------------------------------------------------------
def test_builtin_proxy():
    cat = "内置代理接口"

    r = proxy("GET", "/redirect/mock/json")
    b1 = expect_json("P01", cat, "内置 JSON 首次请求 MISS", r, 200,
                     lambda x: x.get("nonce"))
    hkey = r.headers.get("X-Cache-Key", "")
    STATE["json_hash"] = hkey
    check("P02", cat, "首次请求返回 X-Cache: MISS 与缓存 Key",
          r.headers.get("X-Cache") == "MISS" and len(hkey) == 64,
          "X-Cache=MISS, 64 位 Key",
          f"X-Cache={r.headers.get('X-Cache')} key={hkey[:16]}…")

    r = proxy("GET", "/redirect/mock/json")
    b2 = expect_json("P03", cat, "内置 JSON 第二次请求 HIT", r, 200, None)
    check("P04", cat, "HIT 返回同一 nonce 与同一 Key",
          b1 and b2 and b1.get("nonce") == b2.get("nonce")
          and r.headers.get("X-Cache") == "HIT"
          and r.headers.get("X-Cache-Key") == hkey,
          "nonce 与 Key 均相同", f"nonce_same={bool(b1 and b2 and b1.get('nonce') == b2.get('nonce'))} cache={r.headers.get('X-Cache')}")

    r = proxy("GET", "/redirect/mock/echo", params={"foo": "bar"},
              headers={"Authorization": "Bearer super-secret", "X-Custom": "abc"})
    b = expect_json("P05", cat, "GET 回显 Query 与 Header", r, 200,
                    lambda x: x.get("query", {}).get("foo") == ["bar"])
    if b:
        check("P06", cat, "回显时敏感 Header 被打码",
              b.get("headers", {}).get("Authorization") == "<redacted>",
              "Authorization=<redacted>", str(b.get("headers", {}).get("Authorization")))
        check("P07", cat, "自定义 Header 正常透传",
              b.get("headers", {}).get("X-Custom") == "abc",
              "X-Custom=abc", str(b.get("headers", {}).get("X-Custom")))

    r = proxy("POST", "/redirect/mock/echo",
              json_body={"hello": "world", "n": 1},
              headers={"Content-Type": "application/json"})
    b = expect_json("P08", cat, "POST 回显请求体与 body_json", r, 200,
                    lambda x: x.get("method") == "POST" and x.get("body_json", {}).get("hello") == "world")

    r = proxy("GET", "/redirect/mock/status/404")
    expect_json("P09", cat, "路径变量状态码 /status/404 返回 404", r, 404,
                lambda x: x.get("status") == 404)
    check("P10", cat, "404 状态按 cache_status 缓存",
          r.headers.get("X-Cache") == "MISS", "X-Cache=MISS", r.headers.get("X-Cache", ""))
    r = proxy("GET", "/redirect/mock/status/404")
    check("P11", cat, "404 第二次请求 HIT", r.status_code == 404 and r.headers.get("X-Cache") == "HIT",
          "404 + HIT", f"{r.status_code} {r.headers.get('X-Cache')}")

    r = proxy("GET", "/redirect/mock/status/500")
    expect("P12", cat, "未配置缓存的状态码返回 500", r, 500)
    check("P13", cat, "500 不写入缓存（第二次仍 MISS）",
          r.headers.get("X-Cache") == "MISS", "X-Cache=MISS", r.headers.get("X-Cache", ""))
    r = proxy("GET", "/redirect/mock/status/500")
    check("P14", cat, "500 第二次仍未命中缓存",
          r.status_code == 500 and r.headers.get("X-Cache") == "MISS",
          "500 + MISS", f"{r.status_code} {r.headers.get('X-Cache')}")

    t0 = time.perf_counter()
    r = proxy("GET", "/redirect/mock/delay")
    elapsed = (time.perf_counter() - t0) * 1000
    expect_json("P15", cat, "慢响应 /delay 约 800ms", r, 200,
                lambda x: x.get("delayed_ms") == 800)
    check("P16", cat, "慢响应耗时 ≥ 700ms 且不缓存",
          elapsed >= 700 and r.headers.get("X-Cache") == "BYPASS",
          "≥700ms + BYPASS", f"{elapsed:.0f}ms {r.headers.get('X-Cache')}")

    r = proxy("GET", "/redirect/mock/binary")
    ok = r.status_code == 200 and len(r.content) == 256 and bytes(r.content) == bytes(range(256))
    check("P17", cat, "二进制响应内容为 0..255 共 256 字节", ok,
          "256 字节 0x00..0xFF", f"status={r.status_code} len={len(r.content)}")
    check("P18", cat, "二进制响应保留 Content-Disposition",
          "builtin.bin" in r.headers.get("Content-Disposition", ""),
          "attachment; filename=builtin.bin", r.headers.get("Content-Disposition", ""))
    r = proxy("GET", "/redirect/mock/binary")
    check("P19", cat, "二进制第二次 HIT 且内容一致",
          r.headers.get("X-Cache") == "HIT" and len(r.content) == 256,
          "HIT + 256 字节", f"{r.headers.get('X-Cache')} len={len(r.content)}")

    r = proxy("GET", "/redirect/mock/fail")
    expect_json("P20", cat, "上游 500 返回配置的默认响应（HTTP 200）", r, 200,
                lambda x: x.get("source") == "fallback")
    check("P21", cat, "默认响应标记 X-Cache: FALLBACK",
          r.headers.get("X-Cache") == "FALLBACK", "FALLBACK", r.headers.get("X-Cache", ""))

    r = proxy("GET", "/redirect/mock/intercept")
    expect_json("P22", cat, "拦截未命中返回默认响应", r, 200,
                lambda x: x.get("source") == "fallback")
    check("P23", cat, "拦截未命中标记 FALLBACK",
          r.headers.get("X-Cache") == "FALLBACK", "FALLBACK", r.headers.get("X-Cache", ""))

    # 先切正常模式填充缓存，再切回拦截验证 HIT
    _, rules = get_rules()
    itc = next(x for x in rules if x.get("name", "").startswith("内置 · 拦截模式"))
    p = dict(itc); p["mode"] = "normal"
    r = api("PUT", f"/admin/api/rules/{itc['id']}", json_body=p)
    expect("P24", cat, "内置拦截规则临时切正常模式", r, 200)
    r = proxy("GET", "/redirect/mock/intercept")
    check("P25", cat, "正常模式回源并写入拦截规则缓存",
          r.status_code == 200 and r.headers.get("X-Cache") == "MISS",
          "200 + MISS", f"{r.status_code} {r.headers.get('X-Cache')}")
    p2 = rule_by_id(itc["id"]); p2["mode"] = "intercept"
    api("PUT", f"/admin/api/rules/{itc['id']}", json_body=p2)
    r = proxy("GET", "/redirect/mock/intercept")
    check("P26", cat, "切回拦截模式后命中缓存",
          r.status_code == 200 and r.headers.get("X-Cache") == "HIT",
          "200 + HIT", f"{r.status_code} {r.headers.get('X-Cache')}")

    # 未匹配
    r = proxy("GET", "/redirect/mock/not-found-path")
    expect_json("P27", cat, "无规则匹配返回 404 PASS", r, 404,
                lambda x: x.get("error") == "no rule matched")
    check("P28", cat, "未匹配标记 X-Cache: PASS",
          r.headers.get("X-Cache") == "PASS", "PASS", r.headers.get("X-Cache", ""))


def test_sse():
    cat = "SSE"
    t0 = time.perf_counter()
    r = proxy("GET", "/redirect/mock/sse", stream=True, timeout=30)
    first_body = r.content
    first_ms = (time.perf_counter() - t0) * 1000
    events = first_body.count(b"event: message")
    check("E01", cat, "首次 SSE 录制返回 5 个事件",
          r.status_code == 200 and events == 5, "5 events", f"status={r.status_code} events={events}")
    check("E02", cat, "首次 SSE 标记 RECORD 并写入缓存",
          r.headers.get("X-SSE-Cache") == "RECORD" and r.headers.get("X-Cache-Key"),
          "X-SSE-Cache=RECORD + Key",
          f"{r.headers.get('X-SSE-Cache')} key={r.headers.get('X-Cache-Key','')[:12]}")
    check("E03", cat, "首次 SSE 按 300ms 间隔推送（约 1.2s）",
          first_ms >= 1000, "≥1000ms", f"{first_ms:.0f}ms")
    hkey = r.headers.get("X-Cache-Key", "")
    STATE["sse_hash"] = hkey

    t0 = time.perf_counter()
    r2 = proxy("GET", "/redirect/mock/sse", stream=True, timeout=30)
    second_body = r2.content
    second_ms = (time.perf_counter() - t0) * 1000
    check("E04", cat, "第二次 SSE 回放内容与首次一致",
          second_body == first_body and r2.status_code == 200,
          "内容完全一致", f"len first={len(first_body)} second={len(second_body)}")
    check("E05", cat, "第二次 SSE 标记 REPLAY + HIT",
          r2.headers.get("X-SSE-Cache") == "REPLAY" and r2.headers.get("X-Cache") == "HIT",
          "REPLAY + HIT", f"{r2.headers.get('X-SSE-Cache')} {r2.headers.get('X-Cache')}")
    check("E06", cat, "interval 回放保持约 1.2s 间隔",
          second_ms >= 1000, "≥1000ms", f"{second_ms:.0f}ms")

    # 编辑事件
    payload = {"blocks": [
        "event: audit\ndata: {\"seq\":1,\"text\":\"edited\"}",
        "event: audit\ndata: {\"seq\":2,\"text\":\"edited\"}",
    ], "delays": [0, 50]}
    r = api("PUT", f"/admin/api/entries/{hkey}/sse", json_body=payload)
    d = expect_json("E07", cat, "PUT /entries/{hash}/sse 覆盖事件", r, 200,
                    lambda x: x.get("body_size", 0) > 0)
    r = proxy("GET", "/redirect/mock/sse")
    check("E08", cat, "编辑后回放使用新事件",
          b"event: audit" in r.content and b"edited" in r.content,
          "包含 event: audit / edited", r.text[:300].replace("\n", "\\n"))

    r = api("PUT", f"/admin/api/entries/{hkey}/sse",
            json_body={"blocks": [], "delays": []})
    expect("E09", cat, "SSE 编辑空事件列表返回 400", r, 400)

    r = api("PUT", f"/admin/api/entries/{STATE.get('json_hash','')}/sse",
            json_body={"blocks": ["data: x"], "delays": [0]})
    expect("E10", cat, "非 SSE 条目按事件编辑返回 400", r, 400)

    r = api("PUT", "/admin/api/entries/not-exist/sse",
            json_body={"blocks": ["data: x"], "delays": [0]})
    expect("E11", cat, "编辑不存在 SSE 条目返回 404", r, 404)


# ---------------------------------------------------------------------------
# 5. 缓存管理 / 版本 / 复制
# ---------------------------------------------------------------------------
def test_cache():
    cat = "缓存管理"
    h = STATE.get("json_hash")
    if not h:
        raise RuntimeError("json hash missing")

    r = api("GET", "/admin/api/entries")
    b = expect_json("C01", cat, "缓存列表", r, 200,
                    lambda x: "total" in x and isinstance(x.get("items"), list))
    if b:
        check("C02", cat, "列表包含已缓存的 JSON 条目",
              any(x.get("key_hash") == h for x in b.get("items", [])),
              "包含 json hash", f"total={b.get('total')}")

    r = api("GET", "/admin/api/entries", params={"limit": 1, "offset": 0})
    b = expect_json("C03", cat, "缓存分页 limit=1", r, 200,
                    lambda x: len(x.get("items", [])) <= 1)
    r = api("GET", "/admin/api/entries", params={"q": h[:10]})
    expect_json("C04", cat, "按 Key 前缀搜索缓存", r, 200,
                lambda x: x.get("total", 0) >= 1)

    r = api("GET", f"/admin/api/entries/{h}/body")
    check("C05", cat, "GET 原始响应体", r.status_code == 200 and b"hello from builtin.mock" in r.content,
          "200 + 原始 JSON", f"{r.status_code} len={len(r.content)}")
    orig = r.content
    orig_ct = r.headers.get("Content-Type", "application/json; charset=utf-8")

    r = api("GET", f"/admin/api/entries/{h}")
    d = expect_json("C06", cat, "缓存详情包含变量、Headers、Body", r, 200,
                    lambda x: x.get("key_hash") == h and "resp_headers" in x and "body" in x)

    r = api("GET", "/admin/api/entries/not-exist")
    expect("C07", cat, "缓存详情不存在返回 404", r, 404)
    r = api("GET", "/admin/api/entries/not-exist/body")
    expect("C08", cat, "缓存原始体不存在返回 404", r, 404)

    # 文本编辑
    r = api("PUT", f"/admin/api/entries/{h}", json_body={
        "status": 201, "content_type": "text/plain; charset=utf-8", "body": "edited-by-audit"})
    expect_json("C09", cat, "修改缓存源本内容", r, 200,
                lambda x: x.get("status") == 201 and x.get("body") == "edited-by-audit")
    r = proxy("GET", "/redirect/mock/json")
    check("C10", cat, "修改后代理回放使用新内容", r.status_code == 201 and r.text == "edited-by-audit",
          "201 + edited-by-audit", f"{r.status_code} {r.text[:80]}")

    r = api("PUT", f"/admin/api/entries/{h}", json_body={"status": 999})
    expect("C11", cat, "非法状态码返回 400", r, 400)
    r = api("PUT", f"/admin/api/entries/{h}", json_body={"body": "x", "body_base64": "eA=="})
    expect("C12", cat, "body 与 body_base64 互斥返回 400", r, 400)
    r = api("PUT", f"/admin/api/entries/{h}", json_body={"body_base64": "not-base64!"})
    expect("C13", cat, "非法 Base64 返回 400", r, 400)

    # 还原
    r = api("PUT", f"/admin/api/entries/{h}", json_body={
        "status": 200, "content_type": orig_ct, "body": orig.decode("utf-8")})
    expect("C14", cat, "还原缓存内容", r, 200)

    # 副本
    r = api("POST", f"/admin/api/entries/{h}/variants",
            json_body={"from": "original", "name": "验收副本"})
    v = expect_json("C15", cat, "创建缓存副本", r, 201,
                    lambda x: x.get("name") == "验收副本" and x.get("id"))
    if not v:
        raise RuntimeError("variant creation failed")
    vid = v["id"]
    STATE["variant_id"] = vid

    r = api("GET", f"/admin/api/entries/{h}/variants")
    vl = expect_json("C16", cat, "版本列表包含源本与副本", r, 200,
                     lambda x: x.get("active_id") == "original" and len(x.get("items", [])) == 1)
    r = api("GET", f"/admin/api/entries/{h}/variants/{vid}")
    expect_json("C17", cat, "副本详情", r, 200, lambda x: x.get("id") == vid)
    r = api("GET", f"/admin/api/entries/{h}/variants/not-exist")
    expect("C18", cat, "副本详情不存在返回 404", r, 404)

    r = api("PUT", f"/admin/api/entries/{h}/variants/{vid}", json_body={
        "name": "验收副本（已改）", "status": 418,
        "content_type": "application/json", "body": "{\"teapot\":true}"})
    expect_json("C19", cat, "修改副本内容", r, 200,
                lambda x: x.get("status") == 418 and x.get("name") == "验收副本（已改）")

    r = api("POST", f"/admin/api/entries/{h}/variants/reorder",
            json_body={"ids": [vid, "original"]})
    expect_json("C20", cat, "副本排序到首位", r, 200, lambda x: x.get("active_id") == vid)
    r = proxy("GET", "/redirect/mock/json")
    check("C21", cat, "代理回放使用生效副本并返回 X-Cache-Variant",
          r.status_code == 418 and r.headers.get("X-Cache-Variant") == vid,
          "418 + X-Cache-Variant", f"{r.status_code} {r.headers.get('X-Cache-Variant')}")

    r = api("POST", f"/admin/api/entries/{h}/variants/reorder",
            json_body={"ids": ["original", vid]})
    expect_json("C22", cat, "源本排序回首位", r, 200, lambda x: x.get("active_id") == "original")
    r = proxy("GET", "/redirect/mock/json")
    check("C23", cat, "源本生效时不返回 X-Cache-Variant",
          r.status_code == 200 and "X-Cache-Variant" not in r.headers,
          "200 + 无 variant 头", f"{r.status_code} {r.headers.get('X-Cache-Variant','<absent>')}")

    r = api("POST", f"/admin/api/entries/{h}/variants/reorder",
            json_body={"ids": ["original"]})
    expect("C24", cat, "排序缺少副本 ID 返回 400", r, 400)

    r = api("DELETE", f"/admin/api/entries/{h}/variants/{vid}")
    expect("C25", cat, "删除副本", r, 200)
    r = api("DELETE", f"/admin/api/entries/{h}/variants/{vid}")
    expect("C26", cat, "重复删除副本返回 404", r, 404)

    # 复制缓存（按新变量）
    # 使用内置 /status/404 条目，变量 code=404 -> 新值 code=200
    r = proxy("GET", "/redirect/mock/status/404")
    h404 = r.headers.get("X-Cache-Key", "")
    r = api("POST", f"/admin/api/entries/{h404}/copy", json_body={"vars": {"code": "200"}})
    copied = expect_json("C27", cat, "按新变量复制缓存 code=404→200", r, 201,
                         lambda x: x.get("vars", {}).get("code") == "200")
    if copied:
        h200 = copied.get("key_hash")
        check("C28", cat, "复制后缓存 Key 已变化且响应内容保留",
              bool(h200) and h200 != h404
              and "status" in (copied.get("body") or "")
              and '404' in (copied.get("body") or ""),
              "新 Key + body 仍为 404 内容",
              f"old={h404[:10]} new={(h200 or '')[:10]} body={str(copied.get('body'))[:80]}")
        r2 = api("GET", f"/admin/api/entries/{h200}")
        expect("C29", cat, "新变量缓存详情可读取", r2, 200)
        r2 = proxy("GET", "/redirect/mock/status/200")
        check("C30", cat, "新 Key 可被真实请求命中（回放的是复制的 404 内容）",
              r2.status_code == 404 and r2.headers.get("X-Cache") == "HIT",
              "404 + HIT（复制不改变状态码）", f"{r2.status_code} {r2.headers.get('X-Cache')}")
        api("DELETE", f"/admin/api/entries/{h200}")

    r = api("POST", f"/admin/api/entries/{h404}/copy", json_body={"vars": {"code": "404"}})
    expect("C31", cat, "变量未变化时复制返回 400", r, 400)
    r = api("POST", f"/admin/api/entries/{h404}/copy", json_body={"vars": {"unknown": "1"}})
    expect("C32", cat, "复制时未知变量返回 400", r, 400)
    r = api("POST", "/admin/api/entries/not-exist/copy", json_body={"vars": {}})
    expect("C33", cat, "复制不存在缓存返回 404", r, 404)

    r = api("DELETE", f"/admin/api/entries/{h404}")
    expect("C34", cat, "删除缓存条目", r, 200)
    r = api("DELETE", f"/admin/api/entries/{h404}")
    expect("C35", cat, "重复删除缓存返回 404", r, 404)

    # 二进制替换（在内置 binary 条目上）
    r = proxy("GET", "/redirect/mock/binary")
    hb = r.headers.get("X-Cache-Key", "")
    r = api("PUT", f"/admin/api/entries/{hb}", json_body={
        "status": 200, "content_type": "application/octet-stream",
        "body_base64": base64.b64encode(b"AUDIT!").decode()})
    expect_json("C36", cat, "Base64 替换二进制缓存", r, 200,
                lambda x: x.get("body_size") == 6)
    r = proxy("GET", "/redirect/mock/binary")
    check("C37", cat, "二进制替换后回放 6 字节", r.content == b"AUDIT!",
          "AUDIT!", f"{len(r.content)} bytes")


# ---------------------------------------------------------------------------
# 6. 规则语义 / 模式 / 缓存 Key
# ---------------------------------------------------------------------------
def test_semantics():
    cat = "规则语义与运行模式"
    gid = STATE["audit_group_id"]

    r = proxy("GET", "/redirect/audit/case/basic/42")
    b = expect_json("M01", cat, "GET→POST 变量搬到上游 Header/Body", r, 200,
                    lambda x: x.get("method") == "POST"
                    and x.get("headers", {}).get("X-Id") == "42"
                    and x.get("body_json", {}).get("id") == "42")
    r = proxy("GET", "/redirect/audit/case/basic/99")
    check("M02", cat, "路径变量不同则上游参数不同",
          r.status_code == 200 and '"id": "99"' in r.text and '"X-Id": "99"' in r.text,
          "上游收到 id=99 / X-Id=99", r.text[:300])

    # Query 匹配 + strict_query
    create_rule("M03", "验收 · Query 匹配", path="/case/query", group_id=gid,
                up_path="/echo", up_query=[{"name": "q", "value": "fixed"}],
                mock_query=[{"name": "q", "value": "fixed"}], cache=False)
    r = proxy("GET", "/redirect/audit/case/query", params={"q": "fixed", "extra": "1"})
    expect("M04", cat, "未声明 Query 默认允许（非严格）", r, 200)
    create_rule("M05", "验收 · 严格 Query", path="/case/strict", group_id=gid,
                up_path="/echo", mock_query=[{"name": "q", "value": "fixed"}],
                strict_query=True, cache=False)
    r = proxy("GET", "/redirect/audit/case/strict", params={"q": "fixed"})
    expect("M06", cat, "严格 Query 且只含声明字段匹配成功", r, 200)
    r = proxy("GET", "/redirect/audit/case/strict", params={"q": "fixed", "extra": "1"})
    expect("M07", cat, "严格 Query 出现未声明字段不匹配（404 PASS）", r, 404)
    r = proxy("GET", "/redirect/audit/case/strict", params={"q": "wrong"})
    expect("M08", cat, "Query 值不匹配返回 404", r, 404)

    # JSON Body 匹配
    create_rule("M09", "验收 · JSON Body 匹配", path="/case/body", group_id=gid,
                mock_method="POST", up_method="POST", up_path="/echo",
                mock_body={"mode": "json", "template": '{"id":"${id}","kind":"ok"}'},
                up_headers=[{"name": "X-Body-Id", "value": "${id}"}],
                up_body={"mode": "passthrough"}, cache=False)
    r = proxy("POST", "/redirect/audit/case/body",
              json_body={"id": "7", "kind": "ok", "extra": "allowed"})
    expect("M10", cat, "JSON Body 非严格允许额外字段", r, 200)
    create_rule("M11", "验收 · 严格 JSON Body", path="/case/body-strict", group_id=gid,
                mock_method="POST", up_method="POST", up_path="/echo",
                mock_body={"mode": "json", "strict": True,
                           "template": '{"id":"${id}","kind":"ok"}'},
                up_headers=[{"name": "X-Body-Id", "value": "${id}"}],
                up_body={"mode": "passthrough"}, cache=False)
    r = proxy("POST", "/redirect/audit/case/body-strict",
              json_body={"id": "7", "kind": "ok"})
    expect("M12", cat, "严格 JSON Body 字段一致匹配成功", r, 200)
    r = proxy("POST", "/redirect/audit/case/body-strict",
              json_body={"id": "7", "kind": "ok", "extra": "no"})
    expect("M13", cat, "严格 JSON Body 额外字段不匹配（404）", r, 404)

    # TTL
    create_rule("M14", "验收 · TTL 1 秒", path="/case/ttl", group_id=gid,
                up_path="/json", cache=True, ttl=1)
    r = proxy("GET", "/redirect/audit/case/ttl")
    check("M15", cat, "TTL 规则首次 MISS",
          r.headers.get("X-Cache") == "MISS", "MISS", r.headers.get("X-Cache", ""))
    r = proxy("GET", "/redirect/audit/case/ttl")
    check("M16", cat, "TTL 内第二次 HIT",
          r.headers.get("X-Cache") == "HIT", "HIT", r.headers.get("X-Cache", ""))
    time.sleep(1.3)
    r = proxy("GET", "/redirect/audit/case/ttl")
    check("M17", cat, "TTL 过期后重新 MISS",
          r.headers.get("X-Cache") == "MISS", "MISS", r.headers.get("X-Cache", ""))

    # 缓存关闭
    create_rule("M18", "验收 · 关闭缓存", path="/case/nocache", group_id=gid,
                up_path="/json", cache=False)
    r = proxy("GET", "/redirect/audit/case/nocache")
    check("M19", cat, "关闭缓存时 BYPASS",
          r.headers.get("X-Cache") == "BYPASS", "BYPASS", r.headers.get("X-Cache", ""))
    r = proxy("GET", "/redirect/audit/case/nocache")
    check("M20", cat, "关闭缓存时第二次仍 BYPASS",
          r.headers.get("X-Cache") == "BYPASS", "BYPASS", r.headers.get("X-Cache", ""))

    # 自定义 Key + required
    create_rule("M21", "验收 · 自定义 Key（Header 必填）", path="/case/key", group_id=gid,
                up_path="/json", cache=True, ttl=60,
                key_parts=[{"source": "header", "name": "X-Tenant", "required": True}])
    r = proxy("GET", "/redirect/audit/case/key")
    check("M22", cat, "必需 Key 组成缺失时 BYPASS",
          r.headers.get("X-Cache") == "BYPASS", "BYPASS", r.headers.get("X-Cache", ""))
    r = proxy("GET", "/redirect/audit/case/key", headers={"X-Tenant": "a"})
    ka = r.headers.get("X-Cache-Key", "")
    check("M23", cat, "带 Header 时 MISS 并生成 Key",
          r.headers.get("X-Cache") == "MISS" and ka, "MISS + Key",
          f"{r.headers.get('X-Cache')} {ka[:12]}")
    r = proxy("GET", "/redirect/audit/case/key", headers={"X-Tenant": "a"})
    check("M24", cat, "同 Header 第二次 HIT",
          r.headers.get("X-Cache") == "HIT", "HIT", r.headers.get("X-Cache", ""))
    r = proxy("GET", "/redirect/audit/case/key", headers={"X-Tenant": "b"})
    check("M25", cat, "不同 Header 值产生不同 Key",
          r.headers.get("X-Cache") == "MISS" and r.headers.get("X-Cache-Key") != ka,
          "MISS + 不同 Key", f"{r.headers.get('X-Cache')} {r.headers.get('X-Cache-Key','')[:12]}")

    # singleflight：用可控上游统计真实回源次数
    import concurrent.futures
    import threading
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

    hits = {"n": 0}

    class SlowHandler(BaseHTTPRequestHandler):
        def do_GET(self):
            hits["n"] += 1
            time.sleep(0.7)
            body = b'{"slow":true}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    srv = ThreadingHTTPServer(("127.0.0.1", 18082), SlowHandler)
    th = threading.Thread(target=srv.serve_forever, daemon=True)
    th.start()
    try:
        create_rule("M26", "验收 · 并发 singleflight", path="/case/sf", group_id=gid,
                    up_base="http://127.0.0.1:18082", up_path="/slow",
                    cache=True, ttl=60)
        t0 = time.perf_counter()
        with concurrent.futures.ThreadPoolExecutor(max_workers=6) as ex:
            futs = [ex.submit(proxy, "GET", "/redirect/audit/case/sf") for _ in range(6)]
            rs = [f.result() for f in futs]
        elapsed = (time.perf_counter() - t0) * 1000
        labels = [x.headers.get("X-Cache") for x in rs]
        check("M27", cat, "6 个并发请求只回源一次",
              hits["n"] == 1 and all(x.status_code == 200 for x in rs),
              "上游计数=1，全部 200", f"upstream={hits['n']} labels={labels}")
        check("M28", cat, "并发合并后总耗时 < 2s",
              elapsed < 2000, "<2000ms", f"{elapsed:.0f}ms")
        check("M28b", cat, "并发等待者仍标记 MISS（未体现共享命中）",
              labels.count("MISS") == 6,
              "观察项：6 个 MISS", str(labels),
              "建议为等待者返回 HIT/SHARED 以匹配用户对缓存的感知")
    finally:
        srv.shutdown()
        srv.server_close()

    # 透传模式
    create_rule("M29", "验收 · 透传模式", path="/case/pass", group_id=gid,
                up_path="/json", mode="passthrough", cache=True, ttl=60)
    r = proxy("GET", "/redirect/audit/case/pass")
    check("M30", cat, "透传每次回源并标记 PASSTHROUGH",
          r.headers.get("X-Cache") == "PASSTHROUGH", "PASSTHROUGH", r.headers.get("X-Cache", ""))
    r = proxy("GET", "/redirect/audit/case/pass")
    check("M31", cat, "透传第二次仍 PASSTHROUGH（不读缓存）",
          r.headers.get("X-Cache") == "PASSTHROUGH", "PASSTHROUGH", r.headers.get("X-Cache", ""))

    # 文档符合性：透传 5xx 是否写缓存
    create_rule("M32", "验收 · 透传上游 500", path="/case/pass500", group_id=gid,
                up_path="/status", up_query=[{"name": "code", "value": "500"}],
                mode="passthrough", cache=True, ttl=60)
    r = proxy("GET", "/redirect/audit/case/pass500")
    check("M33", cat, "透传上游 500 原样返回（无 fallback）",
          r.status_code == 500 and r.headers.get("X-Cache") == "PASSTHROUGH",
          "500 + PASSTHROUGH", f"{r.status_code} {r.headers.get('X-Cache')}")
    _, rules = get_rules()
    p500 = next(x for x in rules if x["id"] == STATE["rules"]["验收 · 透传上游 500"])
    p500["mode"] = "intercept"
    api("PUT", f"/admin/api/rules/{p500['id']}", json_body=p500)
    r = proxy("GET", "/redirect/audit/case/pass500")
    check("M34", cat, "【文档符合性】透传 5xx 不应进入缓存，切拦截后不应 HIT",
          r.headers.get("X-Cache") != "HIT",
          "非 HIT（README 写「成功后写入缓存」）",
          f"{r.status_code} {r.headers.get('X-Cache')}",
          "若为 HIT，说明 5xx 被透传写入缓存，可能污染后续回放")

    # 正常模式缓存 5xx + fallback
    fb = {"enabled": True, "status": 200, "content_type": "application/json",
          "body": "{\"fallback\":true,\"why\":\"cached-5xx\"}"}
    create_rule("M35", "验收 · 缓存 5xx 与默认响应", path="/case/cache500", group_id=gid,
                up_path="/status", up_query=[{"name": "code", "value": "500"}],
                cache=True, ttl=60, cache_status=[500], fallback=fb)
    r = proxy("GET", "/redirect/audit/case/cache500")
    check("M36", cat, "上游 5xx 且配置 fallback 时返回默认响应",
          r.status_code == 200 and r.headers.get("X-Cache") == "FALLBACK",
          "200 + FALLBACK", f"{r.status_code} {r.headers.get('X-Cache')}")

    # 上游不可达 + fallback
    create_rule("M37", "验收 · 上游不可达 fallback", path="/case/fail", group_id=gid,
                up_base="http://127.0.0.1:19999", up_path="/x", cache=True,
                fallback={"enabled": True, "status": 200,
                          "content_type": "application/json",
                          "headers": {"Access-Control-Allow-Origin": "*"},
                          "body": "{\"fallback\":true}"})
    r = proxy("GET", "/redirect/audit/case/fail",
              headers={"Origin": "https://app.example"})
    check("M38", cat, "上游不可达时返回默认响应",
          r.status_code == 200 and r.headers.get("X-Cache") == "FALLBACK",
          "200 + FALLBACK", f"{r.status_code} {r.headers.get('X-Cache')}")
    check("M39", cat, "默认响应中的 ACAO 被 CORS 层替换为回显 Origin",
          r.headers.get("Access-Control-Allow-Origin") == "https://app.example"
          and r.headers.get("Access-Control-Allow-Origin") != "*",
          "ACAO=请求 Origin", r.headers.get("Access-Control-Allow-Origin", ""))

    # 无 fallback 的上游不可达
    create_rule("M40", "验收 · 上游不可达无 fallback", path="/case/fail2", group_id=gid,
                up_base="http://127.0.0.1:19999", up_path="/x", cache=True)
    r = proxy("GET", "/redirect/audit/case/fail2")
    check("M41", cat, "上游不可达且无默认响应返回 502",
          r.status_code == 502, "502", str(r.status_code))

    # 拦截未命中无 fallback
    create_rule("M42", "验收 · 拦截未命中无 fallback", path="/case/intercept-miss",
                group_id=gid, mode="intercept", cache=True)
    r = proxy("GET", "/redirect/audit/case/intercept-miss")
    check("M43", cat, "拦截未命中且无默认响应返回 502 FALLBACK",
          r.status_code == 502 and r.headers.get("X-Cache") == "FALLBACK",
          "502 + FALLBACK", f"{r.status_code} {r.headers.get('X-Cache')}")

    # 缓存 5xx 的拦截回退：复用 M32 已进入拦截的 500 缓存
    r = proxy("GET", "/redirect/audit/case/pass500")
    if r.status_code == 500 and r.headers.get("X-Cache") == "HIT":
        p = rule_by_id(STATE["rules"]["验收 · 透传上游 500"])
        p["fallback"] = fb
        p["mode"] = "intercept"
        api("PUT", f"/admin/api/rules/{p['id']}", json_body=p)
        r = proxy("GET", "/redirect/audit/case/pass500")
        check("M44", cat, "拦截命中 5xx 且配置 fallback 时返回默认响应",
              r.status_code == 200 and r.headers.get("X-Cache") == "FALLBACK",
              "200 + FALLBACK", f"{r.status_code} {r.headers.get('X-Cache')}")
    else:
        check("M44", cat, "拦截命中 5xx 且配置 fallback 时返回默认响应", True,
              "依赖 M34 缓存污染结果", "跳过：未形成 5xx 缓存（符合文档）",
              "若 M34 通过则此分支不具备前置条件")


# ---------------------------------------------------------------------------
# 7. 安全与隐私（接口层可观察项）
# ---------------------------------------------------------------------------
def test_security():
    cat = "安全与隐私"
    gid = STATE["audit_group_id"]
    create_rule("SEC01", "验收 · 敏感 Header 变量", path="/case/sensitive",
                group_id=gid, cache=True, ttl=60,
                mock_headers=[{"name": "X-Api-Key", "value": "${key}"}],
                up_headers=[{"name": "X-Key", "value": "${key}"}])
    r = proxy("GET", "/redirect/audit/case/sensitive",
              headers={"X-Api-Key": "api-secret-123"})
    expect("SEC02", cat, "携带敏感 Header 的请求可正常命中规则", r, 200)
    h = r.headers.get("X-Cache-Key", "")
    d = jbody(get_entry(h)) if h else None
    if d:
        check("SEC03", cat, "命中变量快照中的敏感 Header 值被打码",
              d.get("vars", {}).get("key") == "***",
              "vars.key=***", str(d.get("vars", {}).get("key")))
        got = (d.get("req_headers", {}) or {}).get("X-Api-Key")
        redacted = got == "***" or (isinstance(got, list) and got == ["***"])
        gotv = " | ".join(got) if isinstance(got, list) else str(got)
        check("SEC04", cat, "【隐私】缓存请求头中的 X-Api-Key 应打码",
              redacted, "X-Api-Key=***",
              gotv,
              "redactHeaders 只覆盖 Authorization/Cookie 等，未包含 X-Api-Key；变量快照已打码但 Header 原文仍落盘")
    else:
        check("SEC03", cat, "敏感 Header 缓存详情可读取", False, "entry", "missing")

    # 日志 Query 是否原样落盘（README 只承诺变量与 Header 打码）
    proxy("GET", "/redirect/mock/echo", params={"token": "super-secret-query"})
    r = api("GET", "/admin/api/logs", params={"q": "mock/echo", "limit": 20})
    logs = jbody(r) or {}
    raw = any("super-secret-query" in (x.get("query") or "") for x in logs.get("items", []))
    check("SEC05", cat, "日志中的 Query 原样保存（观察项）", raw,
          "原样保存", "包含 token=super-secret-query" if raw else "已打码/未记录",
          "README 未承诺 Query 打码；若用于敏感参数，需在上层避免")

    # 缓存搜索：UI 文案承诺支持规则名/目标 URL
    r = api("GET", "/admin/api/entries", params={"q": "验收 · 敏感 Header 变量"})
    b = jbody(r) or {}
    check("SEC06", cat, "【UI 文案】缓存搜索支持规则名",
          b.get("total", 0) >= 1, "按规则名能命中缓存",
          f"total={b.get('total')}",
          "CacheView 占位符写「搜索 Key、目标 URL、规则名」，后端仅搜 key_display/key_hash，规则名不在其中")

    r = api("GET", "/admin/api/entries", params={"q": "builtin.mock/json"})
    b = jbody(r) or {}
    check("SEC07", cat, "缓存搜索支持目标 URL（UI 文案承诺）",
          b.get("total", 0) >= 1, "按目标 URL 能命中缓存",
          f"total={b.get('total')}",
          "默认 Key 的 key_display 含 target_url，因此目标 URL 搜索可用")

    r = api("GET", "/admin/api/entries", params={"q": h})
    b = jbody(r) or {}
    items = b.get("items", [])
    kd = items[0].get("key_display", "") if items else ""
    check("SEC08", cat, "【隐私】缓存列表 key_display 不应包含敏感 Header 原文",
          "api-secret-123" not in kd, "key_display 不含 api-secret-123",
          kd,
          "默认 Key 的 display 使用原始变量值与 header 值，导致入口列表直接显示 API Key")


# ---------------------------------------------------------------------------
# 8. CORS
# ---------------------------------------------------------------------------
def test_cors():
    cat = "CORS"
    origin = "https://app.example"
    r = api("OPTIONS", "/redirect/mock/json", headers={
        "Origin": origin,
        "Access-Control-Request-Method": "POST",
        "Access-Control-Request-Headers": "X-Test, Authorization",
        "Access-Control-Request-Private-Network": "true",
    })
    check("O01", cat, "预检请求返回 204", r.status_code == 204, "204", str(r.status_code))
    check("O02", cat, "预检回显 Origin 并允许凭据",
          r.headers.get("Access-Control-Allow-Origin") == origin
          and r.headers.get("Access-Control-Allow-Credentials") == "true",
          "ACAO=Origin + ACAC=true",
          f"{r.headers.get('Access-Control-Allow-Origin')} {r.headers.get('Access-Control-Allow-Credentials')}")
    check("O03", cat, "预检允许方法包含 POST",
          "POST" in r.headers.get("Access-Control-Allow-Methods", ""),
          "包含 POST", r.headers.get("Access-Control-Allow-Methods", ""))
    check("O04", cat, "预检回显请求头",
          "X-Test" in r.headers.get("Access-Control-Allow-Headers", ""),
          "包含 X-Test", r.headers.get("Access-Control-Allow-Headers", ""))
    check("O05", cat, "预检包含私有网络许可",
          r.headers.get("Access-Control-Allow-Private-Network") == "true",
          "true", r.headers.get("Access-Control-Allow-Private-Network", ""))
    check("O06", cat, "预检缓存 24 小时",
          r.headers.get("Access-Control-Max-Age") == "86400",
          "86400", r.headers.get("Access-Control-Max-Age", ""))

    r = api("GET", "/redirect/mock/json", headers={"Origin": origin})
    check("O07", cat, "普通响应回显 Origin",
          r.headers.get("Access-Control-Allow-Origin") == origin,
          "ACAO=Origin", r.headers.get("Access-Control-Allow-Origin", ""))
    check("O08", cat, "普通响应带 Vary: Origin",
          "Origin" in r.headers.get("Vary", ""),
          "Vary 包含 Origin", r.headers.get("Vary", ""))
    exposed = r.headers.get("Access-Control-Expose-Headers", "")
    check("O09", cat, "暴露 X-Cache 等自定义响应头",
          "X-Cache" in exposed and "X-Cache-Key" in exposed,
          "包含 X-Cache / X-Cache-Key", exposed)

    r = api("OPTIONS", "/redirect/mock/json", headers={"Origin": origin})
    check("O10", cat, "无 Access-Control-Request-Method 的 OPTIONS 进入规则匹配（404）", r.status_code == 404,
          "404", str(r.status_code))

    r = api("OPTIONS", "/admin/api/groups", headers={
        "Origin": origin, "Access-Control-Request-Method": "GET"})
    check("O11", cat, "管理端不处理预检（无 CORS 头）",
          "Access-Control-Allow-Origin" not in r.headers,
          "无 ACAO", r.headers.get("Access-Control-Allow-Origin", "<absent>"))


# ---------------------------------------------------------------------------
# 8. 日志 / 统计
# ---------------------------------------------------------------------------
def test_logs():
    cat = "日志与统计"
    r = api("GET", "/admin/api/logs")
    b = expect_json("L01", cat, "分页日志与分类计数", r, 200,
                    lambda x: "total" in x and "items" in x and "counts" in x)
    if b:
        c = b.get("counts", {})
        check("L02", cat, "计数字段完整且总和等于全部",
              all(k in c for k in ("all", "hit", "miss", "bypass", "pass", "passthrough", "fallback", "errors")),
              "字段完整", json.dumps(c, ensure_ascii=False))

    r = api("GET", "/admin/api/logs", params={"limit": 1, "offset": 0})
    expect_json("L03", cat, "日志分页 limit=1", r, 200,
                lambda x: len(x.get("items", [])) <= 1)

    r = api("GET", "/admin/api/logs", params={"cache": "HIT"})
    expect_json("L04", cat, "按缓存状态 HIT 筛选", r, 200,
                lambda x: all(i.get("cache") == "HIT" for i in x.get("items", [])))
    r = api("GET", "/admin/api/logs", params={"cache": "ERRORS"})
    expect_json("L05", cat, "按 ERRORS 筛选", r, 200,
                lambda x: all((i.get("status", 0) >= 500 or i.get("error")) for i in x.get("items", [])))
    r = api("GET", "/admin/api/logs", params={"method": "GET"})
    expect_json("L06", cat, "按方法 GET 筛选", r, 200,
                lambda x: all(i.get("method") == "GET" for i in x.get("items", [])))
    r = api("GET", "/admin/api/logs", params={"q": "mock/json"})
    expect_json("L07", cat, "按路径搜索日志", r, 200,
                lambda x: x.get("total", 0) >= 1)

    r = api("GET", "/admin/api/stats")
    st = expect_json("L08", cat, "统计包含条目数、命中率与各状态计数", r, 200,
                     lambda x: all(k in x for k in ("entries", "hits", "misses", "hit_rate", "passthrough", "fallback")))
    if st:
        check("L09", cat, "命中率在 0..1 之间",
              0 <= st.get("hit_rate", -1) <= 1,
              "0..1", str(st.get("hit_rate")))

    r = api("DELETE", "/admin/api/logs")
    expect("L10", cat, "清空日志", r, 200)
    r = api("GET", "/admin/api/logs")
    b = expect_json("L11", cat, "清空后日志总数为 0", r, 200,
                    lambda x: x.get("total") == 0)
    if b:
        check("L12", cat, "清空后 counts.all 为 0",
              b.get("counts", {}).get("all") == 0,
              "all=0", str(b.get("counts", {}).get("all")))


# ---------------------------------------------------------------------------
# 9. 导出 / 导入
# ---------------------------------------------------------------------------
def test_pack():
    cat = "导入导出"
    # 确保有缓存和副本可供导出
    proxy("GET", "/redirect/audit/case/sf")
    h = STATE.get("json_hash")
    if h:
        api("POST", f"/admin/api/entries/{h}/variants", json_body={"name": "导出副本"})

    r = api("POST", "/admin/api/export", json_body={})
    expect("X01", cat, "全量导出 redirect.pack", r, 200)
    pack = None
    try:
        pack = json.loads(r.content.decode("utf-8"))
    except Exception:
        pass
    check("X02", cat, "导出文件格式与版本正确",
          pack and pack.get("format") == "mock-server/redirect-pack" and pack.get("version") == 1,
          "format/version", f"{pack.get('format') if pack else None} v{pack.get('version') if pack else None}")
    if pack:
        STATE["pack"] = pack
        check("X03", cat, "导出包含分组、规则、缓存",
              len(pack.get("groups", [])) >= 2 and len(pack.get("rules", [])) >= 10
              and len(pack.get("entries", [])) >= 1,
              "groups>=2 rules>=10 entries>=1",
              f"groups={len(pack.get('groups',[]))} rules={len(pack.get('rules',[]))} entries={len(pack.get('entries',[]))}")
        check("X04", cat, "导出缓存包含副本",
              any(len(e.get("variants", [])) > 0 for e in pack.get("entries", [])),
              "至少一个 entry 有 variants",
              str(sum(len(e.get('variants', [])) for e in pack.get('entries', []))))

    # 按分组导出
    r = api("POST", "/admin/api/export",
            json_body={"group_ids": [STATE["audit_group_id"]]})
    p2 = None
    try:
        p2 = json.loads(r.content.decode("utf-8"))
    except Exception:
        pass
    check("X05", cat, "按分组导出只包含该分组规则",
          p2 and all(x.get("group_id") == STATE["audit_group_id"] for x in p2.get("rules", []))
          and len(p2.get("groups", [])) == 1,
          "仅 audit 分组", f"groups={len(p2.get('groups',[])) if p2 else None} rules={len(p2.get('rules',[])) if p2 else None}")

    # 按规则导出
    rid = STATE["rules"]["验收 · 变量映射 GET→POST"]
    r = api("POST", "/admin/api/export", json_body={"rule_ids": [rid]})
    p3 = None
    try:
        p3 = json.loads(r.content.decode("utf-8"))
    except Exception:
        pass
    check("X06", cat, "按规则导出只包含指定规则",
          p3 and len(p3.get("rules", [])) == 1 and p3["rules"][0].get("id") == rid,
          "1 条规则", f"rules={len(p3.get('rules',[])) if p3 else None}")

    # 重复导入幂等
    before_rules = len(get_rules()[1])
    import_payload = json.dumps(pack, ensure_ascii=False).encode("utf-8") if pack else b"{}"
    r = api("POST", "/admin/api/import", data=import_payload,
            headers={"Content-Type": "application/json"})
    imp = expect_json("X07", cat, "导入导出的 redirect.pack", r, 200,
                      lambda x: x.get("ok") is True)
    after_rules = len(get_rules()[1])
    check("X08", cat, "重复导入不产生重复规则",
          before_rules == after_rules,
          f"规则数保持 {before_rules}", f"before={before_rules} after={after_rules}")
    if imp:
        check("X09", cat, "导入结果包含分组/规则/缓存计数",
              all(k in imp for k in ("groups", "rules", "entries", "skipped_entries")),
              "字段完整", json.dumps(imp, ensure_ascii=False))

    # 过期缓存跳过
    if pack and pack.get("entries"):
        p4 = json.loads(json.dumps(pack, ensure_ascii=False))
        p4["entries"][0]["expires_at"] = "2000-01-01T00:00:00Z"
        r = api("POST", "/admin/api/import",
                data=json.dumps(p4, ensure_ascii=False).encode("utf-8"),
                headers={"Content-Type": "application/json"})
        expect_json("X10", cat, "导入时跳过已过期缓存", r, 200,
                    lambda x: x.get("skipped_entries", 0) >= 1)

    r = api("POST", "/admin/api/import", data=b"", headers={"Content-Type": "application/json"})
    expect("X11", cat, "导入空文件返回 400", r, 400)
    r = api("POST", "/admin/api/import", data=b"{}", headers={"Content-Type": "application/json"})
    expect("X12", cat, "导入非 pack JSON 返回 400", r, 400)
    bad = {"format": "mock-server/redirect-pack", "version": 999, "groups": [], "rules": [], "entries": []}
    r = api("POST", "/admin/api/import", data=json.dumps(bad).encode(), headers={"Content-Type": "application/json"})
    expect("X13", cat, "导入不支持版本返回 400", r, 400)
    bad2 = {"format": "mock-server/redirect-pack", "version": 1,
            "groups": [{"name": "x", "slug": "bad_slug"}], "rules": [], "entries": []}
    r = api("POST", "/admin/api/import", data=json.dumps(bad2).encode(), headers={"Content-Type": "application/json"})
    expect("X14", cat, "导入非法分组 slug（下划线）返回 400", r, 400)


# ---------------------------------------------------------------------------
# 10. 刷新 / 删除级联
# ---------------------------------------------------------------------------
def test_flush_delete():
    cat = "刷新与级联删除"
    gid = STATE["audit_group_id"]
    r = api("POST", "/admin/api/flush", json_body={"rule_id": STATE["rules"]["验收 · 并发 singleflight"]})
    expect_json("F01", cat, "按规则清空缓存", r, 200, lambda x: x.get("deleted", 0) >= 1)

    r = api("GET", "/admin/api/entries", params={"rule_id": STATE["rules"]["验收 · 并发 singleflight"]})
    expect_json("F02", cat, "指定规则缓存已清空", r, 200, lambda x: x.get("total") == 0)

    # 删除规则级联
    rr = create_rule("F03", "验收 · 待删除并级联", path="/case/delete-me", group_id=gid,
                     up_path="/json", cache=True, ttl=60)
    proxy("GET", "/redirect/audit/case/delete-me")
    r = api("GET", "/admin/api/entries", params={"rule_id": rr["id"]})
    before = jbody(r).get("total", 0)
    r = api("DELETE", f"/admin/api/rules/{rr['id']}")
    expect("F04", cat, "删除规则", r, 200)
    r = api("GET", "/admin/api/entries", params={"rule_id": rr["id"]})
    expect_json("F05", cat, "删除规则级联删除缓存", r, 200,
                lambda x: x.get("total") == 0)

    # 非空分组不能删
    r = api("DELETE", f"/admin/api/groups/{gid}")
    expect("F06", cat, "非空分组删除返回 409", r, 409)
    r = api("DELETE", "/admin/api/groups/not-exist")
    expect("F07", cat, "不存在分组删除返回 404", r, 404)

    # 全量清空
    r = api("POST", "/admin/api/flush", json_body={})
    expect_json("F08", cat, "全量清空缓存", r, 200, lambda x: x.get("deleted", 0) >= 1)
    r = api("GET", "/admin/api/entries")
    expect_json("F09", cat, "全量清空后条目数为 0", r, 200, lambda x: x.get("total") == 0)
    r = api("GET", "/admin/api/stats")
    expect_json("F10", cat, "统计条目数为 0", r, 200, lambda x: x.get("entries") == 0)


# ---------------------------------------------------------------------------
# 11. WebSocket
# ---------------------------------------------------------------------------
def ws_header(headers, name):
    try:
        return headers.get(name)
    except Exception:
        return None


async def ws_case_builtin():
    cat = "WebSocket"
    url = BASE.replace("http://", "ws://") + "/redirect/mock/ws"
    timeout = 5
    try:
        async with websockets.connect(url, compression=None, open_timeout=timeout) as ws:
            welcome = await asyncio.wait_for(ws.recv(), timeout=timeout)
            check("W01", cat, "内置 WS 连接成功并收到开场欢迎帧",
                  "welcome" in welcome, "welcome 帧", welcome[:300])
            hs = getattr(ws, "response", None)
            if hs is not None:
                check("W02", cat, "WS 握手返回 X-Cache: HIT 与组数",
                      ws_header(hs.headers, "X-Cache") == "HIT"
                      and ws_header(hs.headers, "X-WS-Groups") == "2",
                      "HIT + 2 组",
                      f"{ws_header(hs.headers,'X-Cache')} / {ws_header(hs.headers,'X-WS-Groups')}")

            await ws.send("hi")
            a = await asyncio.wait_for(ws.recv(), timeout=timeout)
            t0 = time.perf_counter()
            b = await asyncio.wait_for(ws.recv(), timeout=timeout)
            dt = (time.perf_counter() - t0) * 1000
            check("W03", cat, "发送 hi 回放两组帧",
                  "greeting" in a and "hint" in b, "greeting + hint", f"{a[:80]} / {b[:80]}")
            check("W04", cat, "第二帧按配置延迟约 150ms",
                  dt >= 100, ">=100ms", f"{dt:.0f}ms")

            await ws.send("say hello please")
            c = await asyncio.wait_for(ws.recv(), timeout=timeout)
            d = await asyncio.wait_for(ws.recv(), timeout=timeout)
            check("W05", cat, "contains 匹配 hello 并回放第二组",
                  "Hello!" in c and "bye" in d, "Hello! + bye", f"{c[:80]} / {d[:80]}")

            await ws.send("no-such-group")
            unmatched = False
            try:
                await asyncio.wait_for(ws.recv(), timeout=0.6)
            except asyncio.TimeoutError:
                unmatched = True
            check("W06", cat, "未匹配消息被忽略（不回复不断连）", unmatched,
                  "0.6s 内无回复", "no reply")
    except Exception as e:
        check("W01", cat, "内置 WS 连接与回放", False, "正常回放", f"{type(e).__name__}: {e}")
        return

    # 关闭连接组
    cat = "WebSocket"
    payload = mk_rule("验收 · WS 播完关闭", "/case/ws-close",
                      group_id=STATE["audit_group_id"], mock_method="GET",
                      up_base="http://builtin.mock", up_path="/ws", cache=False,
                      ws={"enabled": True, "groups": [{
                          "name": "close", "match": "exact", "value": "bye",
                          "kind": "text", "frames": [
                              {"kind": "text", "data": "closing", "delay_ms": 0}],
                          "close": True, "close_code": 1000}],
                          "unsolicited": [{"kind": "text", "data": "ready", "delay_ms": 0}]})
    r = api("POST", "/admin/api/rules", json_body=payload)
    b = jbody(r)
    if not b or r.status_code != 201:
        check("W07", cat, "创建 WS 关闭规则", False, "201", f"{r.status_code} {body_preview(r)}")
        return
    url = BASE.replace("http://", "ws://") + "/redirect/audit/case/ws-close"
    try:
        async with websockets.connect(url, compression=None, open_timeout=timeout) as ws:
            ready = await asyncio.wait_for(ws.recv(), timeout=timeout)
            await ws.send("bye")
            frame = await asyncio.wait_for(ws.recv(), timeout=timeout)
            code = None
            try:
                await asyncio.wait_for(ws.recv(), timeout=timeout)
            except websockets.ConnectionClosed as ce:
                code = ce.code
            check("W08", cat, "开场帧 + 命中后播完关闭连接",
                  ready == "ready" and frame == "closing" and code == 1000,
                  "ready / closing / close=1000", f"{ready} / {frame} / close={code}")
    except Exception as e:
        check("W08", cat, "WS 播完关闭连接", False, "close=1000", f"{type(e).__name__}: {e}")


async def ws_case_passthrough():
    cat = "WebSocket 透传录制"

    async def upstream_handler(ws):
        try:
            await ws.send("welcome-upstream")
            async for msg in ws:
                if isinstance(msg, bytes):
                    await ws.send(b"echo-bin:" + msg)
                else:
                    await ws.send("echo:" + msg)
        except websockets.ConnectionClosed:
            pass

    server = await websockets.serve(upstream_handler, "127.0.0.1", 18081,
                                   compression=None)
    try:
        payload = mk_rule("验收 · WS 透传录制", "/case/ws-record",
                          group_id=STATE["audit_group_id"], mock_method="GET",
                          up_base="http://127.0.0.1:18081", up_path="/ws",
                          mode="passthrough", cache=False,
                          ws={"enabled": True, "groups": []})
        r = api("POST", "/admin/api/rules", json_body=payload)
        b = jbody(r)
        if not b or r.status_code != 201:
            check("W09", cat, "创建 WS 透传规则", False, "201", f"{r.status_code} {body_preview(r)}")
            return
        rid = b["id"]
        url = BASE.replace("http://", "ws://") + "/redirect/audit/case/ws-record"
        async with websockets.connect(url, compression=None, open_timeout=6) as ws:
            welcome = await asyncio.wait_for(ws.recv(), timeout=6)
            await ws.send("ping")
            reply = await asyncio.wait_for(ws.recv(), timeout=6)
            check("W10", cat, "透传模式双向转发（含上游开场帧）",
                  welcome == "welcome-upstream" and reply == "echo:ping",
                  "welcome-upstream / echo:ping", f"{welcome} / {reply}")
        await asyncio.sleep(0.5)

        recorded = None
        for _ in range(30):
            ru = rule_by_id(rid)
            if ru and ru.get("ws", {}).get("groups"):
                recorded = ru
                break
            await asyncio.sleep(0.1)
        ok = bool(recorded) and any(
            g.get("value") == "ping" and any("echo:ping" in f.get("data", "") for f in g.get("frames", []))
            for g in recorded.get("ws", {}).get("groups", []))
        check("W11", cat, "断开后自动录制对话组", ok,
              "groups 含 ping→echo:ping",
              json.dumps(recorded.get("ws"), ensure_ascii=False)[:600] if recorded else "未录制",
              "录制写在连接断开时，需轮询规则")
        if recorded:
            check("W12", cat, "录制包含上游开场主动推送",
                  any(f.get("data") == "welcome-upstream" for f in recorded.get("ws", {}).get("unsolicited", [])),
                  "unsolicited 含 welcome-upstream",
                  json.dumps(recorded.get("ws", {}).get("unsolicited"), ensure_ascii=False))

            # 切回正常模式回放录制结果
            p = dict(recorded)
            p["mode"] = "normal"
            r = api("PUT", f"/admin/api/rules/{rid}", json_body=p)
            expect("W13", cat, "录制后切回正常模式", r, 200)
            async with websockets.connect(url, compression=None, open_timeout=6) as ws:
                w2 = await asyncio.wait_for(ws.recv(), timeout=6)
                await ws.send("ping")
                rep2 = await asyncio.wait_for(ws.recv(), timeout=6)
                hs = getattr(ws, "response", None)
                check("W14", cat, "正常模式回放录制对话组",
                      w2 == "welcome-upstream" and rep2 == "echo:ping",
                      "同样帧", f"{w2} / {rep2}")
                if hs is not None:
                    check("W15", cat, "回放握手标记 HIT",
                          ws_header(hs.headers, "X-Cache") == "HIT",
                          "HIT", ws_header(hs.headers, "X-Cache"))
    finally:
        server.close()
        await server.wait_closed()


def test_ws():
    if websockets is None:
        check("W00", "WebSocket", "websockets 库可用", False,
              "import websockets", "缺失", "pip install websockets")
        return
    try:
        asyncio.run(ws_case_builtin())
    except Exception as e:
        check("W00", "WebSocket", "内置 WS 用例执行", False, "无异常",
              f"{type(e).__name__}: {e}", traceback.format_exc()[-500:])
    try:
        asyncio.run(ws_case_passthrough())
    except Exception as e:
        check("W16", "WebSocket 透传录制", "透传录制用例执行", False, "无异常",
              f"{type(e).__name__}: {e}", traceback.format_exc()[-500:])


# ---------------------------------------------------------------------------
# 12. 收尾清理（删除 audit 下规则与分组）
# ---------------------------------------------------------------------------
def cleanup():
    cat = "收尾清理"
    _, rules = get_rules()
    deleted = 0
    for ru in rules:
        if ru.get("group_id") == STATE.get("audit_group_id"):
            r = api("DELETE", f"/admin/api/rules/{ru['id']}")
            if r.status_code == 200:
                deleted += 1
    check("CL01", cat, "删除验收分组下全部规则", deleted > 0,
          ">0", str(deleted))
    r = api("GET", "/admin/api/entries", params={"limit": 1})
    # flush before group delete, in case orphan entries
    api("POST", "/admin/api/flush", json_body={})
    r = api("DELETE", f"/admin/api/groups/{STATE.get('audit_group_id')}")
    expect("CL02", cat, "删除已清空的验收分组", r, 200)
    r = api("GET", "/admin/api/groups", params={"slug": "audit"})
    check("CL03", cat, "验收分组不再存在",
          all(g.get("slug") != "audit" for g in (jbody(r) or [])),
          "无 audit 分组", "ok")


# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------
def main():
    print(f"Mock Server audit: {BASE}")
    try:
        r = api("GET", "/admin/api/stats")
        if r.status_code != 200:
            print(f"server not ready: HTTP {r.status_code}")
            return 2
    except Exception as e:
        print(f"server not reachable: {e}")
        return 2

    suites = [
        ("static", test_static),
        ("groups", test_groups),
        ("rules", test_rules),
        ("builtin_proxy", test_builtin_proxy),
        ("sse", test_sse),
        ("cache", test_cache),
        ("semantics", test_semantics),
        ("security", test_security),
        ("cors", test_cors),
        ("logs", test_logs),
        ("pack", test_pack),
        ("flush_delete", test_flush_delete),
        ("websocket", test_ws),
        ("cleanup", cleanup),
    ]
    for name, fn in suites:
        print(f"[{name}]")
        try:
            fn()
        except Exception as e:
            check(f"SUITE-{name}", name, f"{name} 用例执行异常", False,
                  "无异常", f"{type(e).__name__}: {e}", traceback.format_exc()[-800:])
            print(f"  ABORT {name}: {e}")

    total = len(CASES)
    passed = sum(1 for c in CASES if c["ok"])
    failed = total - passed
    by_cat = {}
    for c in CASES:
        d = by_cat.setdefault(c["category"], {"total": 0, "pass": 0, "fail": 0})
        d["total"] += 1
        d["pass" if c["ok"] else "fail"] += 1
    result = {
        "base": BASE,
        "started_at": STARTED.isoformat(timespec="seconds"),
        "finished_at": now_iso(),
        "total": total,
        "passed": passed,
        "failed": failed,
        "pass_rate": round(passed / total * 100, 2) if total else 0,
        "by_category": by_cat,
        "cases": CASES,
        "trace": TRACE,
        "state": {k: v for k, v in STATE.items() if k != "pack"},
    }
    os.makedirs(os.path.dirname(OUT_JSON), exist_ok=True)
    with open(OUT_JSON, "w", encoding="utf-8") as f:
        json.dump(result, f, ensure_ascii=False, indent=2)
    print(f"\nRESULT {passed}/{total} passed, {failed} failed -> {OUT_JSON}")
    for c in CASES:
        if not c["ok"]:
            print(f"  FAIL {c['id']} [{c['category']}] {c['name']}")
            print(f"       expected: {c['expected']}")
            print(f"       actual:   {c['actual']}")
    return 0 if failed == 0 else 1


if __name__ == "__main__":
    sys.exit(main())
