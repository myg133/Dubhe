# 星锚单进程迁移说明（K6）

本说明给出四个锚模板从 legacy `mcp_server_url`（锚 + 独立 MCP server 双进程）迁到单进程内置组或外部上游的对照配置，并保留 legacy 配置入口用于两阶段迁移与回滚。本说明只提供模板与只读核对方法，不修改任何已部署锚。

## 1. 模板文件对照

| 锚 | legacy 模板（保留，阶段 1 / 回滚） | 单进程模板（阶段 2） | 内置组 | 现网状态文件 |
| --- | --- | --- | --- | --- |
| arch-host | `deploy/arch-anchor/touchpoint.json` | `deploy/arch-anchor/touchpoint.builtin.json` | `builtin_tools.osops`（`read_only:true`，默认不暴露写工具） | 无 |
| arm-host | `deploy/arm-anchor/touchpoint.json` | `deploy/arm-anchor/touchpoint.builtin.json` | `builtin_tools.armops`（只读） | 无 |
| win10-host | `deploy/win10-anchor/touchpoint.json` | `deploy/win10-anchor/touchpoint.builtin.json` | `builtin_tools.desktop`（`read_only:true`，写工具 `desktop.mouse_click`/`desktop.type_text` 默认不暴露） | 无 |
| simcloud | `deploy/simcloud/touchpoint.json` | `deploy/simcloud/touchpoint.builtin.json` | `builtin_tools.simcloud`（`read_only:true`，写工具 `simcloud.instance_create`/`simcloud.instance_terminate` 默认不暴露） | `/var/lib/agentos/simcloud/state.json`（`state_file` 保持连续） |

共同差异：

- 单进程模板移除 `mcp_server_url`，改为 `builtin_tools.<group>.enabled=true`；`mcp_server_name` 保持旧源名（`osops`/`armops`/`desktop`/`simcloud`），因此 `ToolContract.mcp_server`、`qualified_id` 与既有 skill 的 `bound_mcp_server`/LINT-04 不变。
- 内置组默认 `read_only=true`、不写 `write_tools`：只暴露只读工具；需要写能力时必须显式 `read_only:false` 并列出 `write_tools`（同时保留审批/幂等要求），例如 `builtin_tools.osops.write_tools=["osops.restart_unit"]` 且列出 `allowed_restart_units`，`builtin_tools.desktop` 列出 `desktop.mouse_click`/`desktop.type_text`，`builtin_tools.simcloud` 列出 `simcloud.instance_create`/`simcloud.instance_terminate`。
- simcloud 单进程模板把事件源从 `alert-poll`（指向旧 MCP 端口 18083）改为 `simcloud-inventory-poll`（锚内 inventory provider），保留同一 `state_file`；`validateSimcloudSourceRequirement` 要求 `builtin_tools.simcloud.enabled=true`。
- 旧配置（仅 `mcp_server_url`、无新字段）继续合法且行为不变；顶层未知字段继续忽略，新增工具源块内部严格拒绝未知字段（见第 4 节）。

## 2. legacy → 外部上游 `mcp_upstreams[]` 对照

保留旧单上游配置（回滚入口）：

```json
{
  "mcp_server_url": "http://127.0.0.1:18086/mcp",
  "mcp_server_name": "osops",
  "mcp_timeout_ms": 5000
}
```

迁移到新多上游字段（与 `mcp_server_url` 互斥，不能同时出现）：

```json
{
  "mcp_server_name": "osops",
  "mcp_timeout_ms": 5000,
  "mcp_upstreams": [
    {
      "name": "osops",
      "url": "http://127.0.0.1:18086/mcp",
      "enabled": true,
      "timeout_ms": 5000
    },
    {
      "name": "third-party-sample",
      "url": "https://mcp.example.invalid/mcp",
      "enabled": false,
      "timeout_ms": 300000,
      "headers_ref": "auth/main"
    }
  ]
}
```

要点：

- `name` 保持旧 `mcp_server_name` 以维持源名与 `qualified_id` 兼容；名称唯一、不能占用保留名（`osops`/`armops`/`desktop`/`simcloud`/`anchor`/`ir`/`wasm-sandbox`/`bounded-loop`）。
- `headers_ref` 只写本地凭据名（例如 `auth/main`），每次 RPC 由锚本地凭据提供方解析成 HTTP 头；不能写明文令牌/头，也不能覆盖保留头（`Mcp-*`/`Host`/`Content-Type` 等）。
- 第三方上游按 K5 严格契约处理：上游注解只作提示，敏感度缺省 `S3`、副作用缺省最严；关键工具须在 `tool_contracts` 显式声明且只可收紧不可放宽。
- legacy 单上游仍走旧契约合并路径，行为不变；阶段 2 不要在同一锚内同时启用同名来源（内置组与同名上游冲突会 fail-closed）。

## 3. 升级前只读核对：`timeout_ms` 硬上限 300000

K1..K5 引入全局 `mcp_timeout_ms` 与各 `builtin_tools.<group>.timeout_ms`、`mcp_upstreams[].timeout_ms`、`ir_tools.timeout_ms` 的硬上限 `300000`（超过上限启动校验直接失败，错误码 `ERR-CFG-32`）。**升级二进制前必须核对现网 `mcp_timeout_ms` 与各 `timeout_ms`**，确认全部落在 `0..300000`；超限时由运维在维护窗口修改配置（保留旧配置/旧二进制备份用于回滚），本刀不修改任何已部署锚。

Linux（arch-host / arm-host / hub-b simcloud，只读查看配置，不重启、不写文件）：

```bash
jq '{mcp_timeout_ms, builtin_tools: ((.builtin_tools // {}) | with_entries(.value |= {timeout_ms: .timeout_ms})), mcp_upstreams: [.mcp_upstreams[]? | {name, timeout_ms}], ir_tools: (.ir_tools // {} | {timeout_ms})}' /etc/agentos/touchpoint.json
```

没有 `jq` 时用只读 Python：

```bash
python3 -c 'import json; c=json.load(open("/etc/agentos/touchpoint.json")); print({"mcp_timeout_ms": c.get("mcp_timeout_ms"), "builtin_tools": {k: v.get("timeout_ms") for k, v in (c.get("builtin_tools") or {}).items()}, "mcp_upstreams": [{"name": u.get("name"), "timeout_ms": u.get("timeout_ms")} for u in (c.get("mcp_upstreams") or [])], "ir_tools": (c.get("ir_tools") or {}).get("timeout_ms")})'
```

Windows（win10-host，只读）：

```powershell
$c = Get-Content var\win10-host\touchpoint.json -Raw | ConvertFrom-Json
[pscustomobject]@{
  mcp_timeout_ms = $c.mcp_timeout_ms
  builtin_tools = ($c.builtin_tools.PSObject.Properties | ForEach-Object { [pscustomobject]@{ group = $_.Name; timeout_ms = $_.Value.timeout_ms } })
  mcp_upstreams = ($c.mcp_upstreams | ForEach-Object { [pscustomobject]@{ name = $_.name; timeout_ms = $_.timeout_ms } })
  ir_tools = $c.ir_tools.timeout_ms
}
```

核对口径：全局 `mcp_timeout_ms` 与每个 group/upstream/ir `timeout_ms` 为空（使用默认值）或不超过 `300000`；出现负数或大于 `300000` 时先修配置再升级。以上命令只读，不得对已部署锚执行 `systemctl restart`、任务注册变更或配置文件改写。

## 4. 未知字段唯一口径

- 顶层 legacy 配置字段（含 `desktop`/`perception`/`skills`/`tool_contracts`/`sources`/`transport`/`health`/`resilience`/`credentials`/`sandbox`/`retention`/`observability`）继续容忍未知字段，旧配置零改动可加载。
- 新增工具源块内部严格拒绝未知字段（错误码 `ERR-CFG-32`）：`builtin_tools.<group>`、每个 `mcp_upstreams[]` 元素、`ir_tools`。拼写错误不会静默忽略，启动校验直接失败。

## 5. 两阶段迁移与回滚（K7 执行）

1. 阶段 1（只换二进制）：保留 legacy `touchpoint.json` 与旧 `agentos-mcp-*` 进程，只替换 `touchpointd`；验证工具清单/契约/源名/事件/审计与旧版一致。
2. 阶段 2（切配置）：备份 legacy 配置后，把对应 `touchpoint.builtin.json` 安装为现网配置文件；停用并禁用旧 `agentos-mcp-*` unit/任务/守护分支；重启单个 `touchpointd`；核对单一进程、`/readyz`、工具清单同名同契约、无重复工具、审计/对账。写工具仍按第 1 节显式放开，不默认暴露。
3. 回滚：恢复阶段 1 的 legacy 配置与二进制，并重新启用旧 MCP unit/任务/守护；legacy 配置入口与旧契约路径保持可用。
