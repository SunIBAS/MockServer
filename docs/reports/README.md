# 报告目录约定

本目录集中存放项目分析、接口验收与专项测试报告，便于按轮次复用和对比。

## 目录结构

```text
docs/reports/
  README.md                 本文件
  tools/
    api_full_test.py        可复用的全量接口测试脚本
  YYYY-MM-DD/
    项目分析报告.md         当轮主报告
    接口测试明细.md         逐条用例结果（可选，建议保留）
    api_test_results.json   原始机器可读结果
    static_asset_check.txt  静态资源/专项校验输出（按需）
```

## 命名规则

- 每轮报告放独立日期目录：`docs/reports/YYYY-MM-DD/`。
- 同一天多轮时追加序号：`docs/reports/YYYY-MM-DD-2/`，并在主报告开头注明轮次。
- 主报告固定命名 `项目分析报告.md`；原始数据文件保持脚本默认名，便于工具二次处理。
- 不覆盖历史报告；新结论写入新日期目录，或在当轮报告中注明「相对上一轮的变更」。

## 复现全量接口测试

```powershell
# 1) 构建隔离二进制
go build -o "$env:TEMP\mock-audit-server.exe" .

# 2) 准备空库并启动（不要使用默认 8080，避免污染现有数据）
Remove-Item "$env:TEMP\mock-audit\audit.db*" -Force -ErrorAction SilentlyContinue
& "$env:TEMP\mock-audit-server.exe" -addr 127.0.0.1:18080 -db "$env:TEMP\mock-audit\audit.db"

# 3) 另开终端运行测试
python docs\reports\tools\api_full_test.py

# 可选：覆盖地址/输出路径
$env:MOCK_BASE = "http://127.0.0.1:18080"
$env:OUT_JSON = "docs\reports\YYYY-MM-DD\api_test_results.json"
python docs\reports\tools\api_full_test.py
```

## 注意事项

- 脚本会创建 `audit` 分组和若干规则，结束时会删除该分组并 flush；**只应在一次性数据库上运行**。
- 脚本在空库上断言初始 `groups=2/rules=11`；同一数据库重复运行前必须停服务、删除临时库、重启。
- 默认实例 `127.0.0.1:8080` 可能被其它程序占用；测试实例使用 `18080`，不要停止无关进程。
- 报告中的测试值（如 `api-secret-123`）均为合成数据，不是真实凭据。
- 报告目录属于仓库文档产物；`mock_server.db*`、`mock_server.exe*`、`*.log` 等运行产物不应放入本目录。
