# simcloud 模拟云星锚部署说明（R-24）

`simcloud` 是业务系统类星锚（模拟 IT 部门云资源），当前布局由两部分组成：

- `agentos-mcp-simcloud`：独立 MCP server 进程，持有模拟云实例状态（本地状态文件/内存对象），提供工具 `simcloud.instance_create` / `simcloud.instance_list` / `simcloud.instance_terminate`；仅监听回环地址，不触碰任何真实云账号或资源。
- `touchpointd`：按既有触点模式加载 `deploy/simcloud/skills/` 三个 skill 包（`instance.create@1.0.0`、`instance.list@1.0.0`、`instance.terminate@1.0.0`）并连接星核。

单进程迁移（K6）：legacy 模板见 `deploy/simcloud/touchpoint.json`（保留 `mcp_server_url` 与旧 MCP 进程，供阶段 1 与回滚）；单进程模板见 `deploy/simcloud/touchpoint.builtin.json`（移除 `mcp_server_url`，启用 `builtin_tools.simcloud` 并保留 `state_file=/var/lib/agentos/simcloud/state.json`，默认 `read_only:true` 只暴露只读 `simcloud.instance_list`，写工具 `simcloud.instance_create`/`simcloud.instance_terminate` 需显式列出 `write_tools`（等价 `read_only:false`；显式 `read_only:true` 同时给 `write_tools[]` 会冲突拒绝，`read_only:false` 必须配 `write_tools[]`）才暴露；事件源改为锚内 `simcloud-inventory-poll`）。对照与回滚步骤见 `deploy/anchor-single-process-migration.md`；升级前须只读核对现网 `mcp_timeout_ms` 与各 `timeout_ms`（硬上限 `300000`，超限启动失败 `ERR-CFG-32`），命令见该说明第 3 节。

本刀仅在本地完成实现与验证，**不部署**；部署到 hub-b（IT 核）由下一刀双机实测统一执行。以下是给下一刀的部署要点。

## 1. 构建二进制

在仓库根目录执行（Linux amd64 交叉编译，与 cabin1-vm 一致）：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/agentos-mcp-simcloud ./cmd/agentos-mcp-simcloud
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/touchpointd ./cmd/touchpointd
```

目标机（hub-b，`192.168.5.230:2223` 可达的 IT 核 VM）：

- `/opt/agentos/bin/agentos-mcp-simcloud`（0755）
- `/opt/agentos/bin/touchpointd`（如目标机已有同版本可复用；否则同步替换）

## 2. hub-b 侧文件与配置

1. 模拟云状态目录：`/var/lib/agentos/simcloud`（属主 `agentos-tp`，0750），状态文件 `/var/lib/agentos/simcloud/state.json`。首次启动不存在时自动创建；损坏的文件会让 MCP server 启动即失败（fail-closed），需人工处理。
2. skill 包源：将 `deploy/simcloud/skills/` 下三个版本目录复制到 `/etc/agentos/skills-simcloud/`（保持 `instance.create/1.0.0/`、`instance.list/1.0.0/`、`instance.terminate/1.0.0/` 的 `manifest.json`、`procedure.json`、`SKILL.md` 结构，0644/0755 root:root）。该目录只放 simcloud 三个 skill，避免其他触点技能混入清单。
3. 触点配置 `/etc/agentos/touchpoint-simcloud.json`：legacy 模板见 `deploy/simcloud/touchpoint.json`（下面为等价示例，实际 `core_addr` 与证书路径按 hub-b 星核监听与 CA 填写）；单进程模板见 `deploy/simcloud/touchpoint.builtin.json`。

```json
{
  "touchpoint_id": "simcloud",
  "owner_dept": "it-ops",
  "scope": "dept-private",
  "core_addr": "<hub-b 星核 gRPC 地址，如 127.0.0.1:7443>",
  "data_dir": "/var/lib/agentos/simcloud-tp",
  "key_file": "/var/lib/agentos/simcloud-tp/touchpoint.key",
  "mcp_server_url": "http://127.0.0.1:18083/mcp",
  "mcp_server_name": "simcloud",
  "mcp_timeout_ms": 3000,
  "transport": {
    "mode": "mtls",
    "ca_file": "/etc/agentos/ca.crt",
    "cert_file": "/etc/agentos/simcloud.crt",
    "key_file": "/etc/agentos/simcloud.key",
    "server_name": "<hub-b 星核证书 server_name>",
    "trust_domain": "hub-b.agentos.local"
  },
  "sources": [
    {
      "source": "simcloud.inventory",
      "kind": "alert-poll",
      "url": "http://127.0.0.1:18083",
      "schema_id": "simcloud.inventory",
      "schema_version": "1",
      "priority_default": "NORMAL",
      "sensitivity_default": "S1",
      "quota_per_min": 60
    }
  ],
  "skills": {
    "source_dir": "/etc/agentos/skills-simcloud",
    "store_dir": "/var/lib/agentos/simcloud-tp/skills",
    "current": {
      "instance.create": "1.0.0",
      "instance.list": "1.0.0",
      "instance.terminate": "1.0.0"
    }
  },
  "tool_contracts": {
    "simcloud.instance_create": {
      "permissions": ["simcloud.instance.create"],
      "sensitivity": "S1",
      "rollback": "terminate instance via instance.terminate (double approval + strong confirmation) or restore state snapshot",
      "side_effect": "reversible_write"
    },
    "simcloud.instance_list": {
      "permissions": ["simcloud.instance.read"],
      "sensitivity": "S0",
      "rollback": "none",
      "side_effect": "read_only"
    },
    "simcloud.instance_terminate": {
      "permissions": ["simcloud.instance.terminate"],
      "sensitivity": "S2",
      "rollback": "none (irreversible for simulated instance state)",
      "side_effect": "irreversible_write"
    }
  }
}
```

说明：`sources` 为触点配置校验必填项，`simcloud.inventory` 仅占位（`simcloud` 当前不产出事件；轮询器对 `/api/alerts` 404 静默忽略，不产生事件与副作用）。`agentos-mcp-simcloud` 默认监听 `127.0.0.1:18083`（`18082` 在 hub-b 上已由既有 `cabin2-vm` 触点健康端口占用，部署时不要复用）。

4. hub-b 星核配置（重启前备份，只增字段）：
   - `expected_touchpoints` 追加 `{"touchpoint_id":"simcloud","owner_dept":"it-ops","scope":"dept-private","public_key":"<simcloud touchpoint.key 的 ed25519 公钥 base64>"}`（先启动一次 `agentos-mcp-simcloud` 与 `touchpointd` 生成 key，或预先生成 `/var/lib/agentos/simcloud-tp/touchpoint.key`，再把公钥指纹/公钥填入；若 hub-b 已配置 `cold_start.expected_touchpoints`，一并追加 `simcloud`）。
   - 如需 hub-b 本地由控制台/意图直接驱动 simcloud，再按需配置 `triggers`/`funnels`；跨核 A→B 委派由 B 侧 `bridge.delegate` 受理后按 `target_skill` 直接 `SubmitIntent`，不依赖触发器。
   - 重启 hub-b `agentd` 使 `expected_touchpoints` 生效；触点侧分别启动 `agentos-mcp-simcloud` 与 `touchpointd -config /etc/agentos/touchpoint-simcloud.json`。

## 3. systemd 单元建议

单进程模板只保留一个 unit（配置由 `deploy/simcloud/touchpoint.builtin.json` 安装为 `/etc/agentos/touchpoint-simcloud.json`，旧 `agentos-mcp-simcloud` unit 停用并保留为阶段 1/回滚备份）：

```ini
[Unit]
Description=Agent OS simcloud star anchor touchpoint
After=network.target

[Service]
User=agentos-tp
Group=agentos-tp
ExecStart=/opt/agentos/bin/touchpointd -config /etc/agentos/touchpoint-simcloud.json
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
```

为 `simcloud` 触点向 hub-b 星核 CA 申请客户端证书（`simcloud.crt`/`simcloud.key`，0600），与既有 cabin1-vm 做法一致。

## 4. 部署后核验（下一刀双机实测）

1. 本机：`curl -s http://127.0.0.1:18083/healthz` 返回 `{"status":"ok","server":"agentos-mcp-simcloud","backend":"simcloud-state-file"}`。
2. hub-b 控制面 `GET /api/registry`：`simcloud` `connected=true`、`tools=3`、`skills=3`（`instance.create/list/terminate`）、`events=1`。
3. 模拟链路：按 B 核治理审批 `instance.create`（S1 1 人）→ 状态文件出现 `simcloud-i-xxxx`；`instance.list` 只读返回该实例；`instance.terminate` 需 S2 权限 + 2 名互异审批人 + 强确认 `confirm=true`，终止后状态 `terminated`。
4. 越权负例：S1 请求人调用 `instance.terminate` 被 `sensitivity_exceeded` 拦截；`confirm` 非 `true` 被 `strong_confirmation_required` 拒绝且实例保持 `running`。
5. 审计链：`GET /api/audit/verify` 保持 `valid=true`；回执由 simcloud 触点密钥签名、含 `simulated`/`evidence` 字段。
