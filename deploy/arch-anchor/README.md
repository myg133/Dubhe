# Arch 宿主机 OS 星锚（arch-host）部署说明

`arch-host` 是首个真实外部 OS 锚（OS 锚 · systemd 变种），锚定 Arch 宿主机 192.168.5.230。单进程模板（K6）由单个 `touchpointd` 与内置组组成：

- `touchpointd`：按 `touchpoint.builtin.json`（安装为 `/etc/agentos/touchpoint.json`）启用 `builtin_tools.osops`（`read_only:true` 只暴露只读工具 `osops.unit_status` / `osops.service_list` / `osops.query_journal` / `osops.disk_mem_status` / `osops.pacman_query` / `osops.failed_units` / `osops.host_status`；`osops.restart_unit` 等写工具不暴露、调用返回 unknown tool），加载 `skills/arch-os/*` 五个只读 skill（`service_status` / `service_list` / `journal_query` / `disk_mem_status` / `pacman_query`），经 mTLS 连接 cabin1 星核 `192.168.31.156:7443`，并运行事件源：`os-systemd`（systemd-failed-poll，sshd.service）、`os-journal`（journal-unit-poll，sshd.service）、`os-mem`（host-memory-poll，`/proc/meminfo` 水位 warn 75% / critical 90%）。
- legacy 双进程入口保留：`touchpoint.json`（`mcp_server_url` 指向回环 `127.0.0.1:18086` 的旧 `agentos-mcp-osops -readonly`）仍可用于阶段 1 / 回滚；迁移模板与回滚步骤见 `deploy/anchor-single-process-migration.md`。

## 锚侧权限模型（影子期只读）

- 专用账号：`agentos-tp` 非 root（成员 `systemd-journal` 组用于 journal 只读），`touchpointd` 与 MCP server 均以该账号运行；systemd 加固 `NoNewPrivileges=true`、`ProtectSystem=strict`、`ProtectHome=true`、`CapabilityBoundingSet=` 空、`RestrictAddressFamilies` 仅必要协议、`ReadWritePaths=/var/lib/agentos`。
- sudo 白名单：`/etc/sudoers.d/agentos-tp` 为空（只读技能无需特权；写技能本刀不装，后续按设计逐条添加精确命令）。
- 领地声明（fail-closed）：`tool_contracts` 只列 MCP server 暴露的 7 个只读工具（5 个技能绑定工具 + `failed_units`/`host_status`），`osops.restart_unit` 不挂载（`-readonly` 隐藏，调用返回 unknown tool），映射外工具 PEP 以 `unknown_tool` 拒绝；无任意 shell 工具；技能只绑定各自 `bound_tools` 内的只读工具；事件源只盯 `sshd.service` 与内存水位。
- 影子模式：只装只读技能、不装写技能（`service_restart` 等）；影子期开始时间记录在交付证据中，后续按设计以审计对账达标后再放开写。
- locale：两个 systemd 单元固定 `Environment=LC_ALL=C`（宿主机默认 `zh_CN.UTF-8` 会把 `free` 与 `pacman -Qi` 的字段名本地化，导致解析不到 `Mem:`/`Name` 等字段）。

## 安装（root）

1. 构建（Linux amd64，仓库根目录）：`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/touchpointd ./cmd/touchpointd`；旧 `agentos-mcp-osops` 二进制仅作兼容回滚备份。
2. 账号与目录：`useradd -m -G systemd-journal agentos-tp`；`/opt/agentos/bin`（0755 root:root）放 `touchpointd`；`/etc/agentos`（0755 root:root）放 `touchpoint.json`（由 `touchpoint.builtin.json` 安装）、`ca.crt`、`arch-host.crt`（0644）、`arch-host.key`（0600 agentos-tp）；`/var/lib/agentos`（0750 agentos-tp）。
3. 证书：用 cabin1 本地 CA（`var/cabin1/certs/ca.crt` + `ca.key`）按 `shared/identity` 的 `IssueTouchpoint("arch-host","it-ops","dept-private")` 签发 `arch-host.crt` / `arch-host.key`（spiffe://agentos.local/touchpoint/arch-host）。
4. 技能：`/etc/agentos/skills/<skill_id>/1.0.0/{manifest.json,procedure.json,SKILL.md}`（0644 root:root），对应本仓库 `skills/arch-os/*/1.0.0/`。
5. sudoers：`/etc/sudoers.d/agentos-tp`（0440 root:root，空文件），`visudo -c -f /etc/sudoers.d/agentos-tp`。
6. systemd：只安装 `agentos-touchpoint.service`（0644 root:root）→ `systemctl daemon-reload && systemctl enable --now agentos-touchpoint.service`；旧 `agentos-mcp-osops.service` 停用并由部署备份保留作阶段 1/回滚。
7. cabin1 星核：`core.json` 的 `expected_touchpoints` 追加 `{"touchpoint_id":"arch-host","owner_dept":"it-ops","scope":"dept-private","public_key":"<touchpoint.key 内 public_key>"}`（先启动一次 touchpoint 生成 `/var/lib/agentos/touchpoint.key`），备份后重启 agentd。

## 校验

- 宿主：`systemctl status agentos-touchpoint.service agentos-mcp-osops.service`（active）；`curl -s http://127.0.0.1:18086/healthz`；`curl -s http://127.0.0.1:18085/healthz`；`ps -o rss= -C touchpointd,agentos-mcp-osops`（合计 < 30MB）。
- cabin1 控制面 `GET /api/registry`：`arch-host` 的 `connected=true`、`quarantined=false`、tools/skills 与配置一致。
- `GET /api/situation`：出现 `os-mem/memory` 条目（`last_event_type=os.memory.watermark` 或 `os.memory.recovered`）。
- `GET /api/audit/verify`：`valid=true`。

## 回滚

`systemctl disable --now agentos-touchpoint.service agentos-mcp-osops.service`；从 `core.json` 移除 `expected_touchpoints` 的 `arch-host` 条目并重启 agentd；可保留或删除 `/opt/agentos`、`/etc/agentos`、`/var/lib/agentos` 与 `agentos-tp` 账号。

## 单进程迁移样例（K6）

- legacy 模板 `touchpoint.json` 保持 `mcp_server_url` 指向旧 `agentos-mcp-osops`，继续可用；单进程模板见同目录 `touchpoint.builtin.json`：移除 `mcp_server_url`，启用 `builtin_tools.osops`（`read_only:true`，默认只读、不暴露 `osops.restart_unit` 写工具；需要写能力时显式列出 `write_tools`（等价 `read_only:false`；显式 `read_only:true` 同时给 `write_tools[]` 会冲突拒绝，`read_only:false` 必须配 `write_tools[]`）并列出 `allowed_restart_units`）。
- 迁移到外部上游或自定义 `mcp_upstreams[]`（含 `headers_ref`）与两阶段切换/回滚见 `deploy/anchor-single-process-migration.md`。
- 升级前只读核对现网 `mcp_timeout_ms` 与各 `timeout_ms`（硬上限 `300000`，超限启动失败 `ERR-CFG-32`）；核对命令见 `deploy/anchor-single-process-migration.md` 第 3 节。
