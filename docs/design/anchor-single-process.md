# 星锚单进程化：内嵌工具宿主与统一锚二进制（DEC-191）

> 状态：设计定稿（2027-01-02，分支 `design/anchor-single-process` / 工作树 `.worktrees/anchor-single-process`，基于 main `b6fbb22`；本刀只产出设计文档与口径修订清单，不改产品代码、不改 `go.mod`/`go.sum`、不部署、不合并、不推送）。
> 依据：用户 2027-01-02 已定方向——① 锚是单进程，MCP 在锚内部，不再是「锚 + 独立 MCP server」两个常驻进程；锚自己加载 skill / IR 并在本进程内执行 HTTP、CLI 子进程与 workflow（与 x-cli 同构）。② 一个通用锚二进制：内置工具全部编译进去、按配置启用，不按锚类型分二进制。③ x-cli 用 Go 重写 runtime 语义、IR 格式与 x-cli 共用；x-cli 继续作为把 OpenAPI / CLI 变成 skill 的生成工具，锚作为加载并执行的宿主；不走 cgo 链 Rust 库、不保留 x-cli 作为按次子进程。④ 外部 MCP 上游作为正式能力长期保留，`mcp_server_url` 改为可选。⑤ 系统级操作四类（只读直读系统接口、操作类 D-Bus/固定 argv+精确 sudo 白名单、桌面类 Win32/X11、CLI/HTTP 包装即 IR）。⑥ 单进程风险对策（有界执行、通道不被阻塞、高危按次子进程+独立降权、非特权账号+精确白名单+敏感度分级+领地 fail-closed、桌面门留在锚内、锚只执行核下发的授权）。
> 标注约定：**【已核实】**＝对 main `b6fbb22` 的代码/文档逐条核对结果，均带 `文件:行`；**【建议】**＝本设计提出的方向，尚未落地，实现需另立实现刀。引用中的「任务说明称 8 模板」与代码实际的 9 模板不一致时，以代码为准并明示。
> 关联：`docs/design/system-design.md` §2.5、§3.2.10、§3.2.11、§4.5、§5.4、§8.5、§8.9、§10 DEC-129/146/147/187/189；`docs/design/roadmap.md` R-12/MS-13/R-25；`docs/design/system-review-r1.md` D-06/I-12/T-07；`docs/design/desktop-anchor-computer-use.md` §4.2/§4.3；`docs/design/ms13-mcp-binding-eval.md`；`docs/design/anchor-followup-reconcile-response-whitelist.md`（已使用 DEC-190）。
> DEC 编号说明：`system-design.md` §10 表当前最大编号为 DEC-189；`docs/design/anchor-followup-reconcile-response-whitelist.md` 已使用 DEC-190（尚未进入 SD §10 表）。本设计取 **DEC-191** 避免重号。

## 0. 结论速览

| 主题 | 结论 | 关键取舍 |
| --- | --- | --- |
| 单进程 | 一个通用 `touchpointd` 进程内同时承担南向通道、感知器、PEP/审计、技能宿主、内嵌工具宿主与桌面门；不再常驻独立 MCP server | 沿用既有二进制名 `touchpointd`（不改标识符，避免触碰 R-10/P-07）；进程内 MCP 仍是工具契约与暴露方式，协议与审计格式不变 |
| 通用二进制 | 内置工具全部按平台编译进同一二进制，按配置显式启用；不按锚类型分二进制 | 每个锚差异只剩配置、skills 目录、平台构建产物；旧生成的 per-anchor MCP 二进制逐步退场 |
| 工具来源 | 统一锚内工具注册表支持三类来源：内置 Go 工具 / IR 驱动工具（HTTP、CLI、workflow）/ 外部 MCP 上游（可选多个） | 三类来源统一走 PEP、契约、敏感度、领地与审计；工具名全局唯一冲突即拒绝 |
| x-cli | x-cli 保留为生成工具；Go 重写其 runtime 语义，IR 最小集与 x-cli 共用（`ApiSpec`/`Endpoint`/`CliSpec`/`CliTool`/`Workflow` 等） | 不走 cgo、不链 Rust、不按次子进程调用 x-cli；IR 文件随 skill 包签名、计入包摘要与历史版本 |
| 外部 MCP 上游 | 作为正式能力长期保留；`mcp_server_url` 改为可选，新增可选 `mcp_upstreams[]`；单上游旧配置零改动兼容 | DEC-129 的**南向 gRPC 双向流绑定结论维持不变**；仅撤销/修订 R-12「暂不实现、不排期」子结论 |
| 系统操作 | 只读感知直读系统接口（Linux `/proc`、`/sys`、statfs、journal 文件/systemd D-Bus；Windows Win32/WMI）；操作类走 D-Bus 或固定 argv 子进程+精确 sudo 白名单；桌面类 Windows Win32/GDI/DXGI+SendInput、Linux X11（Wayland 降级/按次 helper）；CLI/HTTP 走 IR | 非特权账号、无通用 shell；高危工具保留按次子进程+独立降权；桌面门留在锚内；八层模型不变 |
| 治理与信任 | 锚只执行核下发的授权（RequesterToken/审批凭据/有界授权），不做授权决定；内置工具信任平台二进制，IR 工具信任系统方签名 | IR 工具必须通过 skillpack 分层信任根验签才可执行；`--unsigned` 仅草稿不可执行；S3/不可逆不进入锚内 workflow 合并执行 |
| 兼容 | 旧配置（仅 `mcp_server_url`）行为不变；旧 skill 包绑定工具名不变（内置源沿用 `osops`/`armops`/`desktop`/`simcloud` 名称）；北向与审计格式不变 | 迁移采用「先换二进制保留旧拓扑 → 再切配置启用内置/IR 并停旧 MCP」两阶段；四个现有 MCP server 保留为兼容入口与独立外部上游实现 |
| R-12 | **撤销**「暂不实现、不排期」结论：被 DEC-191 工具注册表吸收，多上游成为注册表的一部分 | 仅撤销 R-12 子结论；不触碰 DEC-129 南向绑定、DEC-03 六项 0/6、MS-13 条件触发状态 |

## 1. 现状对照（已核实）

### 1.1 进程拓扑：目前每个锚常驻两个进程

- **【已核实】**锚运行入口 `cmd/touchpointd/main.go:16-47` 只加载 `touchpoint.json`、构造 `touchpoint.New` 并运行；日志打印 `mcp_server_url`（`cmd/touchpointd/main.go:40`）。`touchpoint.New` 初始化 `MCPClient`（`touchpoint/touchpoint.go:149`），并把 `osRunner` 设为 `osops.ExecRunner`（`touchpoint/touchpoint.go:153`）。
- **【已核实】**`touchpoint.Config` 含 `mcp_server_url`/`mcp_server_name`/`mcp_timeout_ms`（`touchpoint/config.go:22-24`），校验强制 `mcp_server_url` 非空（`touchpoint/config.go:356-358`）。
- **【已核实】**`touchpoint.Run` 先 `BuildManifest`（失败每 300ms 重试直到成功），再启动各感知器、技能监听、清理循环与通道（`touchpoint/touchpoint.go:242-281`）；`BuildManifest` 先调用 `t.mcp.ListTools`，返回空工具即报错（`touchpoint/skills_publish.go:225-232`）。
- **【已核实】**现有 MCP 客户端只实现 HTTP JSON-RPC 2.0 子集：`server/discover`、`tools/list`、`tools/call`（`touchpoint/mcp.go:78-169`），就绪探针也只调用 `server/discover`（`touchpoint/mcp.go:171-174`、`touchpoint/health.go:74-110`）。
- **【已核实】**四个现有 MCP server 都是独立 HTTP 进程，各自只监听回环：
  - `cmd/agentos-mcp-osops/main.go:14` 默认 `127.0.0.1:18081`，`-readonly` 可隐藏写工具；
  - `cmd/agentos-mcp-armops/main.go:14` 默认 `127.0.0.1:18086`；
  - `cmd/agentos-mcp-desktop/main.go:16-27` 默认 `127.0.0.1:18087`，必须传入含 `desktop` 段的 `touchpoint.json`，启动时 `desktop.EnsureLeastPrivilege()`；
  - `cmd/agentos-mcp-simcloud/main.go:17-18` 默认 `127.0.0.1:18083`，可带 `-state` 状态文件。
- **【已核实】**部署配置都按双进程编写：
  - arch-host：`deploy/arch-anchor/touchpoint.json:8-9` 指向 `127.0.0.1:18086/mcp`（`mcp_server_name=osops`）；`deploy/arch-anchor/agentos-touchpoint.service:3-4,13` 依赖 `agentos-mcp-osops.service`；后者 `ExecStart=/opt/agentos/bin/agentos-mcp-osops -addr 127.0.0.1:18086 -readonly`（`deploy/arch-anchor/agentos-mcp-osops.service:13`）；`deploy/arch-anchor/agentos-tp.sudoers` 为空；README 明写由两部分组成（`deploy/arch-anchor/README.md`）。
  - arm-host：`deploy/arm-anchor/touchpoint.json:8-9` 指向 `127.0.0.1:18086/mcp`（`mcp_server_name=armops`）；`deploy/arm-anchor/run-anchor.sh:11-25` 同时守护 `agentos-mcp-armops` 与 `touchpointd` 两个进程；保活由 `start-anchor.sh` + cron `@reboot` 组成（`deploy/arm-anchor/README.md` §3.2）。
  - win10-host：`deploy/win10-anchor/touchpoint.json:8-9` 指向 `127.0.0.1:18087/mcp`（`mcp_server_name=desktop`）；`deploy/win10-anchor/install.ps1:22-45` 构建两个 exe 并注册两个计划任务 `AgentOS-Win10DesktopMCP` 与 `AgentOS-Win10Touchpoint`（Interactive、RunLevel Limited）；`deploy/win10-anchor/README.md` 写明两进程均需在交互式会话 1 运行，服务会话 0 无法截屏/注入。
  - simcloud：`deploy/simcloud/README.md:5` 明确是独立 MCP server + touchpointd 两部分；`deploy/simcloud/README.md:38` 配置 `mcp_server_url=http://127.0.0.1:18083/mcp`；建议的两个 systemd 单元也是两个服务（`deploy/simcloud/README.md` §3）。

### 1.2 工具注册与契约：当前事实来源是单一 MCP server + skill 脚本 + 闭环内部工具

- **【已核实】**`BuildManifest` 的工具来源只有三处：外部 MCP `tools/list`（`touchpoint/skills_publish.go:225-277`）、skill 自带 `.wasm` 脚本工具（`touchpoint/skills_publish.go:278-298`、`touchpoint/skills.go:349-387`）、bounded_loop 功能面与内部工具（`touchpoint/skills_publish.go:299`、`touchpoint/loop_manifest.go:19-44,101-162`）。
- **【已核实】**契约合并规则：`tool_contracts[name]` 覆盖/补全 MCP 注解；未配置敏感度默认 `S3`（`touchpoint/skills_publish.go:239-275`、`touchpoint/touchpoint.go:27-30`）；MCP 工具必须有 `mcp_server`/`mcp_tool_name`（`touchpoint/skills_publish.go:269-270,293-294`、`proto/touchpoint/v1/touchpoint.proto` 的 `ToolContract` 字段 10/11）；脚本工具与 MCP 工具重名即拒绝（`touchpoint/skills_publish.go:281-283`），闭环功能工具与既有工具重名即拒绝（`touchpoint/loop_manifest.go:155-158`）；核侧 `ValidateManifest` 要求至少一个工具、至少一个事件源、工具名全局唯一、`side_effect` 缺省按最严 `IRREVERSIBLE_WRITE`、敏感度缺省 `S3`、skill `bound_tools` 必须全部在清单工具中（`core/registry/registry.go:138-222`）。
- **【已核实】**执行路由在 PEP 内按四个分支：bounded_loop（`touchpoint/pep.go:426-427`）、wasm 脚本沙箱（`touchpoint/pep.go:428-454`、`touchpoint/sandbox.go:118-177`）、熔断后调用外部 MCP（`touchpoint/pep.go:455-497`）以及桌面门预检（`touchpoint/pep.go:395-399`、`touchpoint/desktop_gate.go:65-98`）。写操作必须过审批凭据（`touchpoint/pep.go:401-409`）；复核令牌、工具契约、权限、敏感度、参数摘要、幂等、deadline 均在 PEP 内（`touchpoint/pep.go:343-425`）；回执由锚密钥签名并写幂等表（`touchpoint/pep.go:499-508`）。
- **【已核实】**内部工具（bounded_loop 原语）不进入星核目录，只能由绑定它的 `bounded_loop` skill 调用（`touchpoint/skills_publish.go:341-358`、`touchpoint/loop_manifest.go:101-133`）；功能工具必须是 S2，S3 被排除（`touchpoint/loop_manifest.go:61-93`）。
- **【已核实】**skill 包每版本不可变保存，`source_dir` 监听后重载并上行 `CapabilityManifestChanged`（`touchpoint/skills.go:173-272`、`touchpoint/skills_publish.go:22-129`）；包摘要覆盖包内全部普通文件（`touchpoint/skills.go:389-424`）；L2/L3 文档签名与历史版本回显（`touchpoint/skills.go:574-651`）。
- **【已核实】**skill 契约中的 `bound_mcp_server` 被 linter LINT-04 要求非空且等于配置的 `mcp_server_name`（`anchor/lint/rules_manifest.go:118-132`；设计口径 `docs/design/desktop-anchor-computer-use.md:295`）；但核侧只校验 `bound_tools` 在清单内，不校验 `bound_mcp_server` 与工具 `mcp_server` 一致（`core/registry/registry.go:194-219`）。

### 1.3 系统级操作现状：只读/感知存在子进程，桌面仅 Windows 实现

- **【已核实】**osops 只读工具当前大量起子进程：固定绝对路径 `/usr/bin/systemctl`、`/usr/bin/journalctl`、`/usr/bin/df`、`/usr/bin/free`、`/usr/bin/sudo`（`osops/osops.go:23-28`），`ExecRunner` 用 `exec.CommandContext`（`osops/osops.go:43-65`）；`osops/mcpserver` 的 `queryJournal`、`unitStatus`、`failedUnits`、`hostStatus`、`serviceList` 分别调用这些二进制（`osops/mcpserver/server.go:380,406-420,445,454-458,497`）；写工具 `osops.restart_unit` 硬编码白名单仅 `cron.service`/`rsyslog.service`（`osops/mcpserver/server.go:148-156,614-621`），执行 `sudo -n /usr/bin/systemctl restart <unit>`（`osops/mcpserver/server.go:649`），幂等缓存在进程内存 map（`osops/mcpserver/server.go:622-671`）。
- **【已核实】**触点感知器也有子进程：`systemd-failed-poll` 调 `systemctl list-units` / `systemctl show`（`touchpoint/os_perceiver.go:93,112`），`journal-unit-poll` 调 `journalctl`（`touchpoint/os_perceiver.go:192,208`）；`host-memory-poll` 直读 `/proc/meminfo`（`touchpoint/hostmem_perceiver.go:19,176-182`）；ARM 感知器直读 `/sys`、`/proc/net/dev` 与 cron 文件（`touchpoint/arm_perceiver.go:30-39,75-132,180-241`）。
- **【已核实】**armops 工具以直读 `/proc`、`/sys`、白名单日志为主（`armops/armops.go:15-23,154-241`），仅磁盘统计调用 `/bin/df -kP`（`armops/armops.go:317-331`）；6 个工具全部只读 S1（`armops/mcpserver/server.go:76-127`）。
- **【已核实】**桌面实现是纯 Windows Win32：`desktop/platform_windows.go:52-88` 动态加载 `user32/gdi32/kernel32/dwmapi/advapi32`；截屏用 `CreateDIBSection`+`BitBlt`（`desktop/platform_windows.go:384-410`）；安全桌面检测用 `OpenInputDesktop`（`desktop/platform_windows.go:424-425`）；输入用 `SendInput`（`desktop/platform_windows.go:465-505`）。非 Windows 平台退化为 `unsupportedPlatform` 全部返回不可用（`desktop/platform.go:12-36`）；Linux/macOS 仅实现 `euid==0` 拒绝启动（`desktop/privilege_linux.go:5-7`、`desktop/privilege_darwin.go`）。桌面工具集 5 个（`desktop/mcpserver/server.go:67-120`）：3 个只读（`window_list`/`process_list`/`screenshot`）+ 2 个可逆写（`mouse_click`/`type_text`）；另有生成式 UI 锚 Phase 3 的六个输入工具（`anchor/scaffold/ui_desktop_input_code.go` 与 roadmap 2027-01-01 进度补充），不在 `cmd/agentos-mcp-desktop` 里。
- **【已核实】**桌面门在触点 PEP 内：按 `desktop.` 前缀接管（`touchpoint/desktop_gate.go:65-70`），检查本地急停 latch、影子阶段、参数解析、本地限速、领地预检并写本地审计（`touchpoint/desktop_gate.go:72-124`）；桌面服务自身也有 `EnsureLeastPrivilege` 与白名单哈希校验（`desktop/platform.go:51-61`、`desktop/mcpserver/server.go`、`deploy/win10-anchor/README.md` §2）。
- **【已核实】**simcloud 是纯 Go 模拟云：内存或状态文件（`simcloud/simcloud.go:18-59`），3 个工具 `instance_create/list/terminate`（`simcloud/mcpserver/server.go:64-100`），不触碰真实云账号或资源（`deploy/simcloud/README.md:5-6`）。

### 1.4 脚手架与生成锚：仍是「为每个锚生成配套 MCP server」

- **【已核实】**`anchor/scaffold/templates.go:9-64` 实际有 **9 个模板**（`systemd`、`nonsystemd`、`redis`、`pgsql`、`blank`、`openapi`、`sql`、`cli`、`ui`），不是任务说明里写的 8 个；`cmd/agentos-anchor/main.go:71` 的 usage 也列出 9 个。
- **【已核实】**`anchor new` 生成完整 Go module：`cmd/<id>-mcp/main.go`、`internal/anchor/{meta_gen,tools_gen,tools,policy,backend,server,audit,...}.go`（`anchor/scaffold/scaffold.go:141-219`），并为每锚生成 `deploy/touchpoint.json`（含 `mcp_server_url`，`anchor/scaffold/deploy.go:18-91,59`）、`deploy/<id>-mcp.service`（`anchor/scaffold/deploy.go:129-183,296-300`）、`deploy/anchor-policy.json`、`deploy/run.sh`、`deploy/<id>-supervisor.conf`（`anchor/scaffold/deploy.go:276-303`）。
- **【已核实】**生成锚已实现：HTTP 工具 + 主机白名单 + 响应白名单（`anchor/scaffold/server_code.go:919-1050`、`anchor/scaffold/openapi_whitelist_test.go`）、SQL 模板外部 CLI/代理执行（`anchor/scaffold/sql_external_code.go`、roadmap 2026-12-31 SQL 外部 CLI 进度补充）、CLI 固定 argv + sudo/能力白名单 + 进程树终止（`anchor/scaffold/cli_import.go:23-58,315-400`、`anchor/scaffold/cli_proc_*.go`、`anchor/scaffold/exec_proc_code.go`）、UI 桌面锚平台/输入/策略（`anchor/scaffold/ui_*.go`）、本地审计哈希链与核侧对账（`anchor/scaffold/audit_code.go`）。
- **【已核实】**`anchor skill pack/verify/keygen` 已落地分层信任根（official 内置根 / system-owner 本地信任库 / shared 复核字段；`anchor/skillpack/trust.go:12-24,123-147`、`anchor/skillpack/verify.go`、`anchor/skillpack/pack.go`）；但触点运行时 `touchpoint` 侧当前加载 skill 只做目录/摘要/内容校验（`touchpoint/skills.go:301-425`），尚未调用 `skillpack.Verify` 验签。

### 1.5 x-cli（只读参考）与可共用部分

- **【已核实】**x-cli 是 Rust 工作区，分层为 `x-cli` 主二进制、`x-cli-core`（IR/解析）、`x-cli-runtime`（HTTP/CLI/workflow/JSON-RPC/MCP 传输）、`x-cli-emitter-*`（输出格式）（`E:\MyCode\Rust\x-cli\ARCHITECTURE.md`、`README.md`）。
- **【已核实】**IR 最小类型：`ApiSpec{title,version,description?,base_url?,domains[],endpoints}`（`crates/x-cli-core/src/ir.rs:11-28`）；`Endpoint{id,domain,method,path,operation_id?,summary?,description?,tags[],params[],request_body?,responses[],deprecated}`（`ir.rs:43-79`）；`Workflow{name,description?,inputs[],steps[]}` 与 `WorkflowStep{name,description?,endpoint,depends_on[],inputs}`（`ir.rs:236-300`）；`InputRef` 约定 `$input.xxx` 与 `$steps.<name>.response.body.<path>`（`ir.rs:304-344`）；`CliSpec{tools[]}`、`CliTool{name,description?,command,subcommand[],args[],output}`、`CliArg{name,description?,flag?,shorthand?,position?,required,default?,schema,repeatable}`、`CliOutputType{json,text,yaml,none}`（`ir.rs:352-430`）。
- **【已核实】**x-cli 运行语义：`WorkflowExecutor` 按数组顺序或 `depends_on` 拓扑序执行，解析 `$input`/`$steps`，逐步 HTTP 调用，4xx/5xx 视为 step 失败并终止（`crates/x-cli-runtime/src/workflow_executor.rs:16-180`）；`serve_mcp` 把 workflow 作为工具暴露，未配 workflow 的 endpoint 自动生成透传 workflow（`crates/x-cli-runtime/src/mcp_transport.rs:1-120`）；`cmd_emit` 写出 `SKILL.md`、`workflows/*.yaml`、`.x-cli/ir.json`、`.x-cli/cli.json`，MCP 格式另写 `mcp-tools.json`/`mcp-server.json`（`crates/x-cli/src/main.rs:180-235`、`crates/x-cli-emitter-mcp/src/lib.rs:84-143`、`crates/x-cli-emitter-md/src/lib.rs:86-124`）。
- **【已核实】**x-cli 当前是独立进程通过 stdio JSON-RPC/MCP 暴露工具（`crates/x-cli-runtime/src/transport.rs`、`mcp_transport.rs`），尚未有锚内加载/治理/签名概念；用户决定用 Go 重写 runtime 语义、共用 IR，x-cli 保留为生成工具。

### 1.6 文档现状：工具层口径分散在 SD/review/roadmap

- **【已核实】**`system-design.md` 触点工具层现状：§2.5（`system-design.md:158-170`，MCP 工具层在第 163 行）、§3.2.10 第 7 条 DEC-129 结论（`:367`）、§3.2.11 成本模型与 R-12（`:369-397`，聚合/R-12 在 `:388`，合规缺口 `:395`，多上游开放问题 `:396`）、§4.5 必配表（`:590`）、§5.4 MOD-16/17/18/19（`:846-869`，必填含 `mcp_server_url` 在 `:866`）、§8.5 CTR-C-02（`:1653-1685`，`mcp_server_url` 必填 `:1662`，CTR-C-06 `:1723-1731`）、§8.9 ERR-CFG-10（`:2000`）。
- **【已核实】**roadmap：MS-13 条件项（`roadmap.md:29,57,640-652,716,788`）、R-12 候选不排期（`roadmap.md:161`）、§6.1.3 未开始清单（`roadmap.md:791`）、R-25 生成体系（`roadmap.md:156,733` 与 2026-12-31/2027-01-01 进度补充）。
- **【已核实】**review R1：D-06 成本模型/感知器口径（`system-review-r1.md:46`）、I-12 MCP 2026-07-28 合规缺口（`system-review-r1.md:348`）、T-07 协议姿态（`:32`）、§4「通用星锚被每锚 MCP server 侵蚀」与根信任边界（`:112,157,188-198`）。

## 2. A 边界：单进程后的六项职责与三道边界

### 2.1 六项职责的单进程落点（【已核实】+【建议】）

| 职责 | 现状对照（已核实） | 单进程后落点（建议） | 边界如何守（建议） |
| --- | --- | --- | --- |
| 南向协议 | gRPC 双向流客户端、握手/注册/心跳/信用/命令分发与回执发送在 `touchpoint/channel.go:78-281,526-672` | 原样保留，仍是唯一南向绑定与唯一授权入口 | 不改 `tp.v1` 语义/字段；仍只接受星核签发的 `RequesterToken` + `ApprovalCredential`（`touchpoint/pep.go:119-188,353-409`）；单活动连接与续传游标不变 |
| 事件感知 | 感知器在 `touchpoint/*_perceiver.go`，部分起子进程（`os_perceiver.go:93,112,192,208`）；桌面窗口轮询 `desktop_presence.go` | 保留独立 goroutine；只读感知改直读系统接口/D-Bus，与内置工具共用系统读取层；新增 simcloud 锚内事件源（见 §4/§8） | 感知器独立于工具执行，不被工具调用阻塞；事件仍走本地策略预筛、乱序去重、有界队列与持久化（`touchpoint/touchpoint.go:263-272`、`touchpoint/os_perceiver.go:317-341`） |
| 治理执行 PEP 与审计 | PEP 顺序、令牌/审批/幂等/回执签名与本地桌面审计（`touchpoint/pep.go:343-510`、`touchpoint/desktop_gate.go:72-124`、`touchpoint/skills_publish.go:225-339`） | 成为进程内唯一「授权执行点」：三类工具来源都从同一 PEP 入口按同一顺序路由；工具 handler 只拿参数并返回结果，不接触签名密钥/存储/通道 | 锚只做授权执行与本地防护，不做授权决定；`tool_contracts` 对内置工具只能收紧不能放宽；审计格式与哈希链不变；写操作仍必须审批凭据+幂等键 |
| 技能宿主 | 加载/校验/不可变历史/热发布/L2/L3 在 `touchpoint/skills.go:173-651` 与 `skills_publish.go:22-129` | 保留；扩展解析 skill 包内 IR（`.x-cli/`）并纳入同一包摘要与版本历史；IR 执行前校验系统方签名 | skill↔工具强绑定不变（`bound_tools` 全部在清单；`procedure.json` 仍由核编排消费，见 DEC-189）；IR 工具只从当前版本已签名 skill 包暴露 |
| 工具运行时 | 目前只有外部 MCP 客户端、wasm 沙箱、bounded_loop 内部执行（§1.2） | 统一工具注册表 + 内置 Go 工具 + IR 执行器（HTTP/CLI/workflow）+ 外部 MCP 上游适配 | 有界执行（超时、panic 隔离、输出上限、并发上限、wazero 沙箱）；高危操作保留按次子进程+独立降权；无通用 shell/自由 SQL |
| 桌面门 | 锚内 `desktopGate` 管 `desktop.*`（`touchpoint/desktop_gate.go:65-124`）；桌面服务在独立 MCP 进程与触点内各持有一份 | **留在锚内**并由同一 PEP 调用；内置 `desktop` 工具执行前仍过急停/影子/限速/领地/审计，执行后结果由桌面服务记录 | 桌面门只做本地拒绝（deny-only），不替代核审批；`desktop` 配置与 `EnsureLeastPrivilege` 不变；进程必须运行在能访问交互式桌面的会话 |

### 2.2 授权边界（【建议】）

- **【建议】**单进程不改变授权来源：只有星核能签发 `Command`（含 `RequesterToken` 与可选 `ApprovalCredential`/`BoundedExecutionGrant`）；锚内所有执行路径（内置、IR、外部上游）都必须先经过 `pepExecute` 的令牌校验、工具契约查找、`scope`/`max_sensitivity` 校验、参数摘要、幂等、审批与 deadline 检查（对照现状顺序 `touchpoint/pep.go:353-425`）。
- **【建议】**内置工具与 IR 工具**不得**新增任何「本地直接调用」入口绕过 PEP；健康端点只报告状态不执行工具；工具 handler 接口设计为 `Invoke(ctx, args, policyView) (result, error)`，不传 `*Touchpoint`、不传签名密钥/存储/通道，确保即使内置工具逻辑出错也无法自行签发回执或改清单。
- **【建议】**本地桌面门、影子阶段、限速、领地白名单、本地急停都是「附加拒绝门」，只可能让已被星核授权的调用失败，不能把未授权调用变为允许；`desktopGate.Check` 返回拒绝即写本地审计并回拒绝回执（现状 `touchpoint/desktop_gate.go:72-124`）。
- **【建议】**IR workflow 的授权粒度分两档：① 默认**核逐步编排**：workflow 仅作为 IR 定义与步骤解析来源，由核的 `procedure.json`/多步计划逐步授权执行（维持 DEC-189 的逐步治理与审计）；② 可选**锚内有界 workflow**：仅 S2 可逆写、无 S3/不可逆步骤、无跨源工具、步数/时限预算在契约内声明，星核一次签发类似 `BoundedExecutionGrant` 的授权（沿用 DEC-147/178/179 的有界执行与证据回传模式），锚在预算内执行并返回逐步摘要/证据，超出即停上报。S3/不可逆步骤禁止进入②，必须走①。

### 2.3 领地边界（【建议】）

- **【建议】**领地声明继续 fail-closed，且每个工具来源都必须有独立领地：
  - 内置 OS/ARM 工具：`allowed_units`/`allowed_restart_units`/`allowed_paths`/`allowed_logs`/`allowed_services` 等白名单（对照现有 `osops` 硬编码 `cron/rsyslog` 白名单 `osops/mcpserver/server.go:148-156,614-621` 与 `agentos-tp.sudoers` 空文件 `deploy/arch-anchor/agentos-tp.sudoers`）；
  - 内置桌面工具：沿用 `desktop.allowed_processes`（绝对路径+SHA-256）、区域锁、截图打码/裁剪、限速、急停 latch、本地审计（`deploy/win10-anchor/touchpoint.json:94-121`、`deploy/win10-anchor/README.md` §2、`touchpoint/desktop_gate.go:72-98`）；
  - IR 工具：HTTP host 白名单（禁止任意重定向/跨主机）、CLI 可执行绝对路径+SHA-256+固定 argv、`allowed_paths`、`env_allowlist`、拒绝 shell/解释器/包装器（对照 `anchor/scaffold/cli_import.go:23-58,315-400`）；
  - 外部 MCP 上游：仅配置中的固定 URL/名称，TLS 校验、超时独立、不可达 fail-closed、不自动切换上游（对照 DEC-129 最小模型 `system-design.md:396`）。
- **【建议】**配置/领地从本地配置文件读取（文件系统权限控制，核无远程改写入口，维持 TR-30 `docs/design/desktop-anchor-computer-use.md:872` 口径）；配置缺失/解析失败/白名单为空一律拒绝启动或拒绝相应工具，不回退到全量允许。
- **【建议】**工具名全局唯一、失败即拒绝（现状已有脚本/闭环冲突拒绝 `touchpoint/skills_publish.go:281-283`、`touchpoint/loop_manifest.go:155-158` 与核侧重名拒绝 `core/registry/registry.go:161-163`）；任何来源不得覆盖或遮蔽另一个来源的工具。

### 2.4 故障边界（【建议】）

- **【建议】**单进程把「工具崩溃」与「锚崩溃」的边界合并，必须用进程内隔离补回来：
  - 工具调用统一经过有界执行包装：每次调用独立 `context.WithTimeout`（默认取 `mcp_timeout_ms`，IR/内置可配置但设硬上限）、`recover()` 捕获 panic 并转为失败回执（如 `reason=tool_panic`）、并发信号量（每工具/全局并发上限）、输入/输出字节上限；
  - 事件循环、通道收发、命令分发各自独立 goroutine（现状 `touchpoint/channel.go:156-166,526-567`，命令处理已按 goroutine 启动），禁止工具同步阻塞通道 goroutine；命令执行增加有界 worker 池，避免大量慢工具拖垮内存；
  - 高危写操作（系统重启/服务控制、桌面输入）保留「按次子进程或独立降权」：Linux 固定 argv+精确 sudoers、Windows SCM API/桌面输入按次执行；脚本仍走 wazero 沙箱（`touchpoint/sandbox.go:118-177`）；
  - 进程崩溃由外部 supervisor 拉起（systemd `Restart=always`、Windows 计划任务重启策略、手机 `run-anchor.sh` 循环），状态外置到 `data_dir`（bbolt、skill store、键文件、审计文件），重启后通道重连、事件续传、核侧启动对账按既有路径收敛（既有幂等表与回执 `touchpoint/pep.go:499-508`，核侧启动对账 `system-design.md` §2.2/§3.2.6）。
- **【建议】**写操作的进程内崩溃窗口要补强：现状 PEP 在执行完成后写幂等表（`touchpoint/pep.go:501-508`），若执行中崩溃可能既无完成回执也无 `in_progress` 记录；单进程下任何内置工具 panic 都不能让写操作变成「不可判定的已执行」。建议对写工具先写 `in_progress` 幂等占位/本地审计意图（对齐生成锚 TR-28 两阶段审计与 review I-08 的建议），执行后替换为最终结果；对账按该占位判定。
- **【建议】**独立 MCP 上游故障仍保持独立故障域（子进程/远端失败只影响对应工具源，不拖垮锚）；内置工具失败同样返回失败回执并计入按工具熔断（沿用 `touchpoint/mcp.go:176-374` 熔断语义，键改为 `source+tool`）。

### 2.5 失去进程隔离后的权限模型（八层模型不变）

- **【已核实】**锚侧权限模型是八层纵深防御（OS 账号最小权限、领地声明 fail-closed、skill↔工具强绑定、凭证本地保险库、本地限速与预算、本地急停、高敏本地确认可选项、命令来源验证），对应 TR-13..TR-30（`docs/design/desktop-anchor-computer-use.md:790-847,849-870`）。
- **【建议】**单进程只移除「MCP server 进程 vs touchpoint 进程」这一道 OS 进程边界，八层全部保留并调整落点：第 1 层改为整个锚进程只用一个非特权账号（`agentos-tp`；启动拒绝 root/管理员维持 `cmd/touchpointd/main.go:22-24`、`desktop/platform.go:51-61`）；第 2/3/4/5/6/8 层继续由 PEP、桌面门、配置与凭据提供方在进程内强制（`touchpoint/pep.go:343-510`、`touchpoint/desktop_gate.go:72-124`、`touchpoint/credentials.go:58-185`、`touchpoint/skills_publish.go:225-339`）；第 7 层默认关闭口径不变（DEC-154）。
- **【建议】**新增的进程内防线：工具 handler 窄接口不接触密钥/存储/通道；`checkimports` 增加依赖规则（内置工具包不得 import 通道、签名密钥或主装配包）；IR 执行器只通过注入的受控 HTTP/CLI 执行器工作；不可信扩展只允许 wasm 沙箱或外部上游（网络/进程边界），不把任意脚本/解释器编译进内置工具。
- **【建议】**残余风险如实登记：同一地址空间内，内置 Go 工具的逻辑缺陷或 Go 运行时内存破坏（较 C 类低但非零）可能影响 PEP 与签名密钥；因此内置工具集必须保持小、白名单、代码审阅与负例测试；高危动作仍走按次子进程+独立降权，把「能造成系统级副作用」的代码放在子进程/内核/内核接口侧，而不是长期驻留锚内存。

## 3. B 锚内工具注册表与三类工具来源

### 3.1 注册表模型（【建议】）

- **【建议】**在锚内增加统一 `tool.Registry`，每条记录包含：全局唯一 `name`、`source`（来源类型与来源名，如 `builtin:osops`、`ir`、`upstream:<name>`、`wasm-sandbox`、`bounded-loop`）、描述、`input_schema`/`output_schema`、`side_effect`、`permissions[]`、`sensitivity`、`idempotent`、`rollback`、`compensation_tool`、`tool_version`、`tags[]`、`timeout_ms`、handler 引用；其中 `source` 对应的 `mcp_server` 名称写入 `ToolContract.mcp_server`，`mcp_tool_name` 写工具名，**proto 字段与编号不改**（`proto/touchpoint/v1/touchpoint.proto` 的 `ToolContract` 字段 10/11），核侧/北向无需改动。
- **【建议】**核心不变：`BuildManifest` 仍产出同结构的 `CapabilityManifest`（工具契约 + skill 索引 + 事件源 + 连接信息，签名后上行，`touchpoint/skills_publish.go:312-337`）；核侧 `ValidateManifest` 仍按现有规则校验（`core/registry/registry.go:138-222`）；`tool_contracts` 配置继续按工具名覆盖/补齐（`touchpoint/skills_publish.go:239-274`）。

### 3.2 三类来源的注册、发现、启停与契约

| 来源 | 注册与发现 | 启停 | 契约与敏感度声明 | 信任与校验 |
| --- | --- | --- | --- | --- |
| 内置 Go 工具 | 编译期按平台文件注册描述符与 handler；启动时并入注册表；`BuildManifest` 直接枚举已启用项 | `builtin_tools.<group>.enabled` 显式启用（默认关闭，保持旧配置行为不变）；组内 `read_only` 省略时默认按 true 处理，显式给出 `write_tools[]` 视为写启用（等价 `read_only:false`），仅当显式 `read_only:true` 又给 `write_tools[]` 时冲突拒绝，`read_only:false` 必须配合 `write_tools[]`；平台不支持且该组 `enabled=true` 时配置校验失败 fail-closed（`enabled=false` 的组在任意平台可加载） | 描述符编译期必须填齐必填契约字段；敏感度/副作用有代码内下限；`tool_contracts` 仅允许**收紧**（提高敏感度、提高副作用等级、增加权限/tags/版本），不允许降低或清空权限，否则启动校验拒绝 | 信任平台二进制（部署包签名/镜像校验/可执行文件哈希记录）；配置只做启用与领地收紧；无运行时自签 |
| IR 驱动工具（HTTP/CLI/workflow） | skill 包内 `.x-cli/ir.json`、`.x-cli/cli.json`、`workflows/*.yaml` 随 `LoadFromSource` 读取并解析；在 `BuildManifest` 前注册 | `ir_tools.enabled`（建议默认 false；新配置显式 true）+ `skills.current` 指定当前版本；新增/切换 skill 版本经 `PublishSkills`/`source_dir` 监听热载（`touchpoint/skills_publish.go:22-129`） | 工具契约在 skill `manifest.json` 的 IR 元数据与 `tool_contracts` 中声明；缺省按最严 S3/IRREVERSIBLE；必须有 `sensitivity_confirmed=true`（草稿 LINT-10 阻断）；workflow 契约取各步骤最大值；HTTP 主机白名单、CLI 可执行哈希/固定 argv/路径/环境白名单 | 信任系统方签名：复用 `anchor/skillpack` 分层信任根（official 内置根/system-owner 本地信任库/shared 复核字段；`anchor/skillpack/trust.go:12-24,123-147`）验签且包摘要覆盖 IR 文件；`--unsigned` 仅草稿不可执行；未签名/验签失败/越包路径/未知字段/超限一律拒绝加载 |
| 外部 MCP 上游 | 配置 `mcp_upstreams[]` 或兼容字段 `mcp_server_url`；启动/重连/发布时调用现有 `server/discover` 与 `tools/list`（`touchpoint/mcp.go:117-133`） | 每个上游独立 `enabled`（默认 true）；不可达 fail-closed，不自动切到其他上游；`mcp_server_url` 与 `mcp_upstreams[]` **互斥**：同时存在时配置拒绝（无 legacy 优先例外，避免来源歧义） | 继续沿用 MCP 注解 + `tool_contracts` 合并（`touchpoint/skills_publish.go:239-277`）；上游是外部不可信输入，注解只作提示，敏感度缺省 S3、副作用缺省最严；建议关键工具在 `tool_contracts` 显式声明 | 信任配置与网络边界（本地配置文件决定 URL/名称，核不能远程修改）；TLS 校验；2026-07-28 合规在接入第三方上游前补齐（见 §9 H/I-12） |

- **【建议】**注册顺序固定为：平台内置工具（编译期注册）→ 过滤配置启用 → 加载已安装 skill（当前版本）并解析/验签 IR → 连接已启用外部上游并拉取工具列表 → 合并、冲突检查、生成签名清单；任一步失败在启动时拒绝启动/在热载时保持旧清单不变并记录错误（对照现状 `touchpoint.Run` 重试构建清单与 `PublishSkills` 先加载后构建 `touchpoint/touchpoint.go:249-262`、`touchpoint/skills_publish.go:85-129`）。
- **【建议】**工具发现对核仍只有 `CapabilityManifest` 一条路径；events 源仍来自 `sources[]`（`touchpoint/skills_publish.go:303-311`）。内置/IR/外部三类工具的出现/消失/契约变更都通过现有 `diffManifests` + `CapabilityManifestChanged` 上报（`touchpoint/skills_publish.go:131-201,113-127`）。

### 3.3 命名与冲突规则（【建议】）

- **【建议】**工具名格式：`<namespace>.<tool>`，namespace 为小写字母数字/下划线/连字符，全局唯一；内置组固定命名空间 `osops`、`armops`、`desktop`、`simcloud`、`anchor`（通用基线工具如 `anchor.health/status/list`），外部上游与 IR 工具不得使用这些保留命名空间。
- **【建议】**为兼容现有 skill 包与已部署锚，内置工具名保持与原 MCP 工具一致：`osops.*`、`armops.*`、`desktop.*`、`simcloud.*`；源名称也沿用 `osops`/`armops`/`desktop`/`simcloud`，这样 `ToolContract.mcp_server`、`qualified_id`（`core/registry/registry.go:125-135`）与审计中的工具名对迁移锚保持不变。
- **【建议】**IR 工具名来自 workflow 名与 `CliTool.name`；OpenAPI endpoint 仅在生成透传 workflow 或显式声明后暴露（与 x-cli MCP 语义一致，`crates/x-cli-runtime/src/mcp_transport.rs:8-12`）；必须带业务系统前缀并全局唯一。IR 源名建议固定为 `ir`（skill 绑定 `bound_mcp_server: "ir"`），避免与外部上游/内置组混淆。
- **【建议】**冲突即拒绝：同名工具、同名上游/来源、保留命名空间占用、跨来源同名均使清单构建失败（fail-closed），不提供「后注册覆盖先注册」或自动改名；这与现有脚本/闭环冲突拒绝（`touchpoint/skills_publish.go:281-283`、`touchpoint/loop_manifest.go:155-158`）和核侧重名拒绝（`core/registry/registry.go:161-163`）一致。
- **【建议】**修订 LINT-04：`bound_mcp_server` 仍必填，但语义改为「skill 的 `bound_tools` 全部属于该工具来源名」（内置组名/`ir`/上游名）；旧配置只配 `mcp_server_name` 时保持与旧规则等价（源名取 `mcp_server_name`）。不支持一个 skill 跨工具来源绑定（维持 DEC-129「skill 单上游强绑定」原则，`system-design.md:396`）；如未来需要跨来源 workflow，另立决定。

### 3.4 锚内多工具源如何让「原生多上游」成立；R-12 结论评估（【建议】）

- **【已核实】**R-12 的原结论是「暂不实现、不排期；维持单数 `mcp_server_url` + 聚合 MCP server 优先」，触发条件是单触点确需直连 ≥2 个 MCP 上游且聚合模式无法满足按上游健康/超时/熔断隔离、独立生命周期/升级，或第三方无法经聚合器接入（`docs/design/system-design.md:388,396`、`docs/design/roadmap.md:161`）。
- **【建议】**单进程工具注册表把来源抽象成注册表的一项，多个外部 MCP 上游只是同一注册表中的多个 `upstream:<name>` 项：每个上游独立 URL/超时/连接/健康/熔断/启停，工具名统一全局冲突检查，PEP 按来源路由；不需要为多上游另造第二套机制。内置与 IR 来源也走同一抽象，因此「原生多上游」是注册表的自然结果，而不是独立候选项目。
- **【建议】**结论：**撤销 R-12「暂不实现、不排期」**，改为「R-12 被 DEC-191 锚内工具注册表吸收；`mcp_upstreams[]` 作为注册表的可选配置项按只增不改实现（若实现刀暂缓，仍不再维持『不排期』表述）」。理由：① 用户已定外部 MCP 上游为正式长期能力且 `mcp_server_url` 可选，单上游限制已不成立；② 多源注册表使 per-upstream 隔离/健康/熔断/生命周期成本接近零；③ 旧「触发条件」已由能力提供方式本身满足，继续保留会造成文档与实现相反。
- **【建议】**不动的部分：DEC-129 的**南向绑定结论维持**（唯一 gRPC 双向流、不切换、不并行双跑、星核不直连外部/系统 MCP 上游；`system-design.md:367`）；DEC-03 六项仍 0/6；MS-13 仍为条件触发/未启动（`roadmap.md:640-652,788`）；跨部门/跨 scope/S3 强隔离仍要求独立锚（`system-design.md:396`）。
- **【建议】**第三方上游合规：一旦连接外部第三方 MCP server，现有客户端子集不发 2026-07-28 `_meta` 与 `Mcp-Method`/`MCP-Protocol-Version`/`Mcp-Name` 头（review I-12，`system-review-r1.md:348`；`touchpoint/mcp.go:78-115`）会成为阻塞项；外部上游实现刀必须补客户端头/`_meta`/版本校验与 conformance 用例，或明确只支持自控 legacy 上游。

## 4. C 内置工具范围与平台分层

### 4.1 内置工具分组与现有 MCP server 对应（【已核实】+【建议】）

| 内置组 | 对应现有 MCP server / 代码 | 现有工具（已核实） | 单进程内置口径（建议） | 平台 |
| --- | --- | --- | --- | --- |
| `osops` | `cmd/agentos-mcp-osops`、`osops/mcpserver/server.go:86-167` | 7 只读：`query_journal`/`unit_status`/`failed_units`/`host_status`/`service_list`/`disk_mem_status`/`pacman_query`；1 写：`restart_unit`（硬白名单 `cron.service`/`rsyslog.service`，`server.go:148-156,614-621`） | 只读改直读系统接口：`/proc`、`/sys`、`statfs`（替代 `df`/`free`）、systemd D-Bus（替代 `systemctl` 查询）、journal 文件或 journal D-Bus（替代 `journalctl`）；`pacman_query` 读本地 pacman 数据库文件；`restart_unit` 保留**按次固定 argv 子进程** `sudo -n systemctl restart <unit>` + 精确 sudoers（或 systemd D-Bus + 精确 polkit，二选一、仍需人工审阅），默认 `read_only=true` 不暴露写工具 | Linux（systemd / 非 systemd 可裁剪）；默认关闭 |
| `armops` | `cmd/agentos-mcp-armops`、`armops/mcpserver/server.go:76-127` | 6 只读：`host_status`/`mem_disk_status`/`proc_list`/`service_status`/`log_tail`/`power_net_status` | 全部直读 `/proc`、`/sys`、白名单日志文件；`df -kP` 改 `statfs`；日志继续逐行脱敏、拒绝符号链接；白名单原硬编码（`armops/armops.go:116-125`）迁入配置默认同值且 fail-closed | Linux（arm64/amd64，chroot/容器/Android 内核；不依赖 systemd） |
| `desktop` | `cmd/agentos-mcp-desktop`、`desktop/mcpserver/server.go:67-120`、`desktop/platform_windows.go` | 5 工具：`window_list`/`process_list`/`screenshot`（只读 S1）+ `mouse_click`/`type_text`（可逆写 S2）；生成式 UI 锚另有 6 个输入工具（`anchor/scaffold/ui_*`，`roadmap.md` 2027-01-01 进度补充） | 桌面服务内嵌进锚，工具仍经桌面门；Windows 用现成 Win32/GDI/DXGI 截屏 + `SendInput`（`desktop/platform_windows.go:52-88,384-410,465-505`）；Linux 提供 X11 只读/X11 输入（若具备实现条件，否则只读或明确不支持），Wayland 全局截屏/输入注入 fail-closed 降级或按次 helper；输入写工具需显式开启并保持影子/审批/领地/急停/限速 | Windows（完整）；Linux X11（建议部分，Wayland 降级）；其他平台不注册、启用即配置校验失败 |
| `simcloud` | `cmd/agentos-mcp-simcloud`、`simcloud/simcloud.go`、`simcloud/mcpserver/server.go:64-100` | 3 工具：`instance_create`/`instance_list`/`instance_terminate` | 纯 Go 对象内嵌进锚；状态文件路径配置化（沿用 `/var/lib/agentos/simcloud/state.json` 现状，`deploy/simcloud/README.md:26`）；建议同时提供锚内 `simcloud-inventory-poll` 事件源，替代现在指向 MCP 端口的占位 `alert-poll`（见 §8.5） | 跨平台；默认关闭（仅配置启用） |
| `anchor` | 现有生成锚的基线工具 `<system>.health/status/list`（`anchor/scaffold/templates.go:102-131`） | 各生成锚的 `health`/`status`/`list` | 通用锚提供 `anchor.health`/`anchor.status`/`anchor.list` 基线只读工具（配置启用）；生成锚的输出改为配置+skill，不再生成单独 MCP 二进制 | 跨平台；默认关闭 |

- **【建议】**「内置」的边界：只有平台/OS 自身只读感知、系统级受控操作、桌面与内置模拟云这些**必须在锚主机本地执行且没有第三方服务承载**的能力编译进二进制；业务系统（OpenAPI、数据库、业务 CLI、第三方 MCP）一律不做成内置 Go 代码，走 IR 或外部 MCP 上游。这样保持「不按锚类型分二进制」且避免业务知识进入二进制（D27）。
- **【建议】**四类系统级操作的统一实现口径：
  1. **只读感知**：直读系统接口，不起子进程。Linux 用 `/proc`、`/sys`、`statfs`、journal 文件或 systemd D-Bus；Windows 用 Win32 API / WMI（无子进程）。现有 `os_perceiver.go` 的 `systemctl`/`journalctl` 子进程调用与 `osops` 只读工具同步迁移到同一「系统读取层」，保证感知器与工具都无子进程。
  2. **操作类**：systemd D-Bus 或固定 argv 子进程 + 精确 sudo 白名单。参数只允许白名单枚举/校验后的 token（沿用 `osops.ValidUnitName` 思路，`osops/osops.go:75-88`），禁止 shell、禁止通配、sudoers 逐条人工审阅（沿用 `anchor/scaffold/cli_import.go:315-400` 的 sudo 规则与 token 禁则）；Windows 走服务控制管理器 API（SCM），不提供通用 shell。
  3. **桌面类**：Windows Win32 GDI/DXGI 截屏 + `SendInput`；Linux X11 截屏/输入（Wayland 全局截屏与输入注入受限，需降级为只读/不可用或按次 helper）；所有桌面调用仍过本地桌面门与领地（`touchpoint/desktop_gate.go:65-98`、`desktop/platform_windows.go:384-505`）。
  4. **CLI/HTTP 包装**：即 IR 执行逻辑，统一由 IR 执行器（固定 argv 子进程、无 shell；HTTP 主机白名单、响应上限、超时、重定向禁止、凭证不经 argv/日志）处理；不再为每个 CLI/HTTP 业务系统生成独立 Go MCP server。

### 4.2 平台分层（【建议】）

- **【建议】**同一源码按 Go 文件名后缀/构建标签分平台实现（如 `builtin/osops_linux.go`、`builtin/desktop_windows.go`、`builtin/desktop_linux.go`、`builtin/armops_linux.go`），注册函数在平台文件中 `init()` 或由平台注册表返回；不支持平台不注册描述符，配置启用该组时启动校验直接报错（fail-closed），不会出现「配置了但静默无工具」。
- **【建议】**项目「代码文件零注释」硬约束下，优先用文件名后缀（`_linux.go`/`_windows.go`）而不是 `//go:build` 注释来表达平台差异，避免触发 commentlint；平台能力差异（D-Bus、X11、Win32、SCM、WMI）各自封装在对应文件，核心注册表/契约/执行器不感知平台。
- **【建议】**构建矩阵仍按 OS/ARCH 产出（Linux amd64/arm64、Windows amd64），但**不再按锚类型（os/middleware/business、systemd/nonsystemd）分二进制**；`cmd/agentos-anchor` 保留为构建/打包/校验 CLI，不承担运行时职责。

### 4.3 与现有 MCP server 的搬迁方式与保留策略（【建议】）

- **【建议】**搬迁顺序：先抽取/复用纯服务层（`osops` 解析器与白名单、`armops` 采集器、`desktop.Service`、`simcloud.Cloud`），内置适配器直接调用同一服务层；再让现有四个 `cmd/agentos-mcp-*` 变成调用同一服务层的薄 HTTP 包装（避免两份逻辑漂移）；最后接入锚内工具注册表。现有 `desktop` 服务本身就是独立包（`desktop/service.go`），`simcloud` 也是独立包（`simcloud/simcloud.go`），`armops`/`osops` 已有纯解析与 runner 注入（`osops/mcpserver/server.go:22-46`），拆分成本低。
- **【建议】**四个 `cmd/agentos-mcp-*` 保留为**兼容入口**与**独立外部上游实现**：① 未迁移的锚/旧测试继续用 `mcp_server_url` 接入；② 第三方或独立安全域部署仍可用它们作为外部 MCP server；③ 新功能不再加到这四个二进制（安全修复保留），文档标记兼容/遗留；不设强制删除日期，建议至少在所有部署锚迁移验收通过并经过一个版本周期后再由用户决定是否移除（与 `mcp_server_url` 长期可选一致）。
- **【建议】**生成式锚（scaffold）的 `cmd/<id>-mcp` 是另一类：它是「每锚一个 MCP 二进制」，与通用锚二进制方向冲突。建议后续实现刀把 `anchor new` 改为默认只生成配置、skills（含 IR）与部署文件，不再生成 `cmd/<id>-mcp` 与 `internal/anchor` Go 源码；已有生成锚在重新生成前可继续把其生成的 MCP server 当外部上游接入通用锚（保留兼容路径）。模板里的本地审计/固定 argv/哈希校验/白名单语义迁入通用锚的 IR 执行器与内置工具，不丢弃。
- **【建议】**simcloud 迁移注意：其配置目前用占位 `alert-poll` 源指向 MCP server 端口（`deploy/simcloud/README.md` §2 说明轮询 404 静默忽略）；MCP server 进程停掉后该占位源会连接失败并每轮空转，且 `sources` 校验要求至少一个事件源（`touchpoint/config.go:211-213,359-361`）、核侧也要求至少一个事件源（`core/registry/registry.go:220-222`）。建议在 simcloud 内置实现时新增锚内事件源 kind（如 `simcloud-inventory-poll` 读进程内云状态），或在迁移配置中改指向一个有效但无副作用的本地源；不能通过删除事件源来规避。

## 5. D IR 契约（与 x-cli 共用的最小集）

### 5.1 共用字段最小集（【已核实】x-cli 定义 +【建议】锚侧采用）

| 类型 | 锚侧必须支持/消费的字段 | 仅保留兼容/可忽略字段 | 锚侧约束（建议） |
| --- | --- | --- | --- |
| `ApiSpec` | `title`, `version`, `endpoints`（按 id 索引） | `description`, `base_url`, `domains[]` | `base_url` 仅作默认基址，必须命中主机白名单；`domains` 只做元数据，不参与治理；endpoints 数量/大小设上限（如 ≤200，单文件 ≤4 MiB） |
| `Endpoint` | `id`, `method`, `path`, `params[]`, `request_body` | `domain`, `operation_id`, `summary`, `description`, `tags[]`, `responses[]`, `deprecated` | 方法白名单 GET/POST/PUT/PATCH/DELETE/HEAD/OPTIONS；`id` 稳定唯一；`path` 参数必须与 `params` 匹配；`request_body.content_type` 仅接受 `application/json`（其余 fail-closed）；`responses` 可用于响应白名单元数据但不做业务语义解析 |
| `Param` | `name`, `location`, `required`, `schema` | `description` | `location` 支持 path/query/header；`cookie` 建议拒绝（凭证统一走本地 CredentialProvider，避免 cookie 将凭据带入 IR）；参数名/数量/深度限额 |
| `SchemaRef`/`ResolvedSchema` | `name`, `json_schema` | `description`, `resolved`, `kind`/`properties`/`required`/`items`/`recursive` | 用 `json_schema` 生成工具 `input_schema` 并做最小类型/必填校验；不引入外部 JSON Schema 库依赖，未知/不支持 schema 关键字 fail-closed；`$ref` 仅包内解析（对应 x-cli `resolved`） |
| `Workflow` | `name`, `steps[]`（`name`, `endpoint`, `depends_on[]`, `inputs`） | `description`, `inputs[]`（`name`, `type`, `description`, `default`） | DAG 环检测、步骤名唯一、endpoint 必须存在（对照 `crates/x-cli-core/src/workflow.rs:91`）；单 workflow ≤32 步、输入参数限额；输入引用仅允许 `$input.<name>` 与 `$steps.<name>.response.body.<dotted.path>`（`ir.rs:304-344`） |
| `CliSpec`/`CliTool`/`CliArg` | `name`, `command`, `subcommand[]`, `args[]`, `output` | `description`, `CliArg.description/default/schema/repeatable` | 仅暴露 `CliTool` 为工具；`command` 必须是绝对路径且命中锚配置 `allowed_paths`；可执行文件 SHA-256 在 skill 包策略中声明并每次执行前校验；`arg_template` 固定 argv 无 shell；禁用 shell/解释器/包装器族（沿用 `anchor/scaffold/cli_import.go` 尽力拦截+人工审阅）；`output` 支持 text/json/yaml/none，提取 JSON 失败按失败回执 |
| 不进入最小集 | — | x-cli `auth.example.yaml`、CLI auth flags、JSON-RPC/MCP 传输类型、emitter 输出格式 | 锚侧凭证只从 `CredentialProvider` 取（`touchpoint/credentials.go:58-185`），不读 IR 中任何明文凭证/令牌；工具不直接暴露原始 HTTP endpoint（仅 workflow/CLI 工具，对应 x-cli MCP 语义） |

- **【建议】**IR 目录约定直接兼容 x-cli 输出：skill 包根下 `.x-cli/ir.json`、`.x-cli/cli.json`（可选）、`workflows/*.yaml`（可选）；锚侧在 `manifest.json` 增加可选 `ir` 声明块（仅锚使用，不改 x-cli IR 结构）：声明 IR 文件路径（必须在包内，经 `resolveWithinDir` 校验，参考 `touchpoint/skills.go:274-299`）、暴露的工具名/来源、每工具契约元数据、HTTP 主机白名单、CLI 可执行哈希/`allowed_paths`/`env_allowlist`/超时、workflow 预算与 S2 有界执行开关。这些字段全部进包摘要并由 skillpack 签名覆盖。

### 5.2 锚侧加载与校验（【建议】）

- **【建议】**加载时机：启动 `New`（`touchpoint/touchpoint.go:112-179`）与 `LoadFromSource`/`PublishSkills`（`touchpoint/skills.go:173-272`、`touchpoint/skills_publish.go:85-129`）时读取当前版本 skill 包内 IR；解析失败/校验失败使该次加载失败（fail-closed，保留上一版清单不变，对齐现有 `PublishSkills` 先 `LoadFromSource` 失败即返回旧版本的语义 `touchpoint/skills_publish.go:98-104`）。
- **【建议】**校验规则：文件大小/节点数/深度/步数/参数数上限；拒绝绝对路径/`..`/符号链接越包（复用 `resolveWithinDir`）；拒绝外部 `$ref` 与外部 URL；`base_url`/endpoint 主机必须在白名单；`extra`/未知字段严格模式拒绝（或按版本白名单白名单化允许）；工具名/契约/`sensitivity_confirmed` 必须通过 linter（在现有 LINT-01..29 上新增 IR 规则：IR 文件完整性、工具映射、主机白名单、CLI 可执行声明、workflow 敏感度/副作用取最大值、禁止 S3/不可逆进入锚内有界 workflow）；加载成功后 `ToolContract` 进入注册表，`BuildManifest` 合并并签名。

### 5.3 签名与信任根（【建议】）

- **【建议】**内置工具：信任平台二进制（部署时由 OS 包管理/镜像签名/二进制哈希与 root-owned 安装目录保证；锚进程内不逐工具签名）；配置只能启用与收紧，不能降低内置契约下限。
- **【建议】**IR 工具：信任系统方签名。复用 `anchor/skillpack` 现有分层信任根（`trust.go:12-24,123-147`）：official 用内置根；system-owner 用本地信任库 `system_owner_keys`；shared 复用同一签名格式且必须带严格 lint 报告与人工复核字段（reviewer/reviewed_at_ms/review_note）；`--unsigned` 仅作显式草稿标记，**运行时不得执行未验签或仅结构核验的包**。验签必须同时校验包摘要覆盖 IR 文件/工作流/策略文件（现有 `PackageDigest` 覆盖目录内全部普通文件，`touchpoint/skills.go:389-424`）与 manifest 声明的文件摘要；信任库路径在锚配置中显式声明（如 `ir_tools.trust_file`），缺失/损坏 fail-closed。
- **【建议】**外部 MCP 上游：信任本地配置与网络 TLS 边界；不因为上游自报注解就降低敏感度/副作用下限。

### 5.4 热载与历史版本（【建议】）

- **【建议】**沿用现有机制：skill 包按 `skill_id/version` 不可变保存（`touchpoint/skills.go:173-272`），IR 文件随版本目录只读保留；`PublishSkills`/`source_dir` 监听重载后重建 IR 工具与清单并上行 `CapabilityManifestChanged`（`touchpoint/skills_publish.go:85-129,225-339`）；历史版本继续通过 L2/L3 按版本返回（`touchpoint/skills.go:574-651`），审批恢复按 `skill_ref` 版本拉旧包。
- **【建议】**兼容红线：同一工具名在同一锚内的 `input_schema`/`side_effect`/`sensitivity` 语义升级要遵循「只增不改」或升 `tool_version`/换新工具名；IR 工具契约变化随 skill 版本变化时，核侧已有的 `pinned_versions`/`tool_schema_digests` 与审批恢复校验会拦截不匹配，但历史版本 skill 若仍绑定同名工具，要求新版本工具契约对旧参数保持向后兼容；破坏性变更必须换工具名或新 major skill 版本，不能静默改变同名工具契约。
- **【建议】**IR workflow 的历史版本：仅按 `skills.current` 版本对外暴露工具；旧版本 workflow 只在审批恢复取旧 skill 时作为上下文核对，不在清单里暴露旧版本工具（与现有 `Index()` 只列当前版本一致，`touchpoint/skills.go:536-572`）。

## 6. E 配置与协议变更

### 6.1 `touchpoint.json` 增改字段（【建议】）

| 字段 | 现状（已核实） | 变更（建议） | 默认与兼容 |
| --- | --- | --- | --- |
| `mcp_server_url` | 必填（`touchpoint/config.go:356-358`；SD CTR-C-02 `:1662`；ERR-CFG-10 `:2000`） | 改为**可选**；为空表示不启用 legacy 单上游；与 `mcp_upstreams[]` 互斥（同时非空校验拒绝） | 旧配置原样可用：非空即按单一外部上游处理，源名取 `mcp_server_name`（默认 `mcp`），行为与旧版一致 |
| `mcp_server_name` | 默认 `mcp`（`touchpoint/config.go:219-221`） | 保留；语义为 legacy 单上游的源名（迁移时填写内置组名可保持 `qualified_id`/LINT-04 兼容） | 不变 |
| `mcp_timeout_ms` | 默认 5000（`touchpoint/config.go:222-224`） | 保留为全局默认工具调用超时；外部上游/内置/IR 可各自覆盖，但受硬上限 | 不变 |
| `builtin_tools` | 无 | 新增可选对象：按组（`osops`/`armops`/`desktop`/`simcloud`/`anchor`）配置 `enabled`（默认 false）、`read_only`（默认 true）、`write_tools[]`（或 `read_only:false` 显式列出写工具）、领地白名单（如 `allowed_units`/`allowed_restart_units`/`allowed_paths`/`allowed_logs`/`allowed_services`）、`state_file`、`timeout_ms` | 缺省全关；旧配置不启用任何内置工具，行为不变；桌面领地仍沿用既有 `desktop` 配置块 |
| `ir_tools` | 无 | 新增可选对象：`enabled`（默认 false）、`trust_file`（system-owner/shared 信任库路径）、可选全局主机白名单/限额 | 缺省关闭；开启后仅加载当前已签名 skill 包内 IR 工具 |
| `mcp_upstreams[]` | 无（R-12 仅设计，`system-design.md:396`） | 新增可选数组：`{name, url, timeout_ms?, enabled?, headers_ref?}`；名称唯一且非保留名；每上游独立健康/超时/熔断/启停、不自动切换 | 缺省空；列表存在时不允许同时设置 `mcp_server_url`；启用上游不可达启动 fail-closed（保留现有 `Run` 重试语义或直接启动失败，见 §10 风险） |
| `desktop` / `perception` / `skills` / `tool_contracts` / `sources` / `transport` / `health` / `resilience` / `credentials` / `sandbox` / `retention` / `observability` | 既有（`touchpoint/config.go:15-46`） | **只增不改**：保留字段与语义；`skills` 增加 IR 文件随包加载（不新增必填字段）；`health`/`readyz` 检查项扩展见 §6.4；`tool_contracts` 配置不得降低契约下限（内置工具仅允许收紧、不允许放宽或清空权限/敏感度/副作用/幂等/回滚/tags/tool_version），对 IR 工具作为契约声明/覆盖，对外部上游保持旧规则 | 旧配置零改动可加载 |

### 6.2 校验与错误码（【建议】）

- **【建议】**修订 ERR-CFG-10：从必填列表中移除 `mcp_server_url`，保留 `touchpoint_id|owner_dept|core_addr|data_dir is required` 与 `at least one source is required`（事件源）。新增 **ERR-CFG-32**（新编号，不改旧码）：`touchpoint: at least one tool source is required`，以及工具源配置校验失败（不支持的平台内置组、`builtin_tools` 白名单为空/非法、`mcp_upstreams` 重名/保留名/URL 非法、`mcp_server_url` 与 `mcp_upstreams` 同时设置、`ir_tools.trust_file` 缺失/非法、工具名冲突等）；启动校验拒绝启动，错误文案不泄露密钥/令牌。
- **【建议】**保留各来源独立校验：内置组 `enabled=true` 但当前平台未注册 → ERR-CFG-32 fail-closed；`builtin_tools.<group>.read_only=false` 但未列出写工具 → 拒绝；IR 包校验失败按其错误原因（签名失败/缺 IR/超限/越包）拒绝加载当前版本并保留旧版本，不启动带未知 IR 工具的清单。

### 6.3 向后兼容与只增不改原则（【建议】）

- **【建议】**协议层：`tp.v1` 语义、字段编号、错误码、Task/Manifest/Receipt/审计格式一律不变；`ToolContract.mcp_server`/`mcp_tool_name` 语义仍为「实际路由/来源与工具名」，只是来源可以是内置组、`ir` 或外部上游名；`CapabilityManifest` 结构不变；不新增 proto 字段（如需来源类型展示，用 `tags[]` 派生或文档约定，不改线）。
- **【建议】**配置层：只新增可选字段，不删除/不改名旧字段；未知字段口径统一为「顶层 legacy 配置字段继续忽略未知字段（现有 `json.Unmarshal` 行为，`touchpoint/config.go:161-178`），新增工具源块 `builtin_tools.<group>`、`mcp_upstreams[]` 元素、`ir_tools` 内部严格拒绝未知字段（ERR-CFG-32）」；旧配置（有 `mcp_server_url`、无新字段）在新二进制下与旧二进制行为等价（工具清单、源名、契约、健康检查语义）。
- **【建议】**skill 层：旧 skill 包不改即可迁移（内置工具名/源名沿用旧 `osops`/`armops`/`desktop`/`simcloud`）；新增 IR 是可选能力（需 `ir_tools.enabled` + 签名包）；`bound_mcp_server` 仍必填，LINT-04 修订为按来源匹配。
- **【建议】**核侧：不需要改 `core/registry` 校验、编排、治理或北向协议；最多在文档/控制台展示中标注工具来源（可选派生）。

### 6.4 对北向与审计格式的影响（【建议】）

- **【建议】**北向：任务视图、审批卡、审计查询、能力目录、控制台只见工具名/契约/skill，与单进程/多进程无关；`qualified_id=<touchpoint_id>/<mcp_server>/<tool_name>`（`core/registry/registry.go:125-135`）因 `mcp_server` 保持旧名（迁移锚）而不变；IR 新工具来源名 `ir` 为新增值，不改变旧数据解码。
- **【建议】**审计：核侧审计记录格式与 `record_hash` 口径不变；锚侧本地审计（TR-28 哈希链 `anchor/scaffold/audit_code.go`）字段不变，新增工具来源可由工具名前缀/注册表派生，不新增未版本化字段破坏既有链校验；PEP 回执 `reason` 沿用短码规范化（`pepRejectCategory`，`touchpoint/pep.go:20-44`），新增失败原因（如 `tool_timeout`/`tool_panic`/`host_not_allowed`/`command_not_allowed`/`ir_error`）只用稳定前缀、不落参数原文与凭据；写操作两阶段意图/结果语义与 `local_audit_failed*` 处理保持一致（`touchpoint/pep.go:512-529` 与 DEC-146 实现进展）。
- **【建议】**健康检查：`GET /readyz` 响应保持既有 `storage`/`mcp`/`channel` 键（`touchpoint/health.go:74-110`）并**只增** `tools` 检查（内置/IR 注册表已加载、已启用上游可达）；无外部上游时 `mcp` 视为 `ok` 或标 `disabled`（需在实现时固定口径并更新测试），全部检查通过才 200。

## 7. F 部署形态

### 7.1 一个二进制 + 一个配置 + skills 目录（【建议】）

- **【建议】**部署单元统一为：`touchpointd`（通用锚二进制，按目标 OS/ARCH 构建）+ `touchpoint.json`（含内置启用/IR/可选上游/桌面/感知/传输）+ `skills/`（`source_dir`/`store_dir`，skill 版本包内可含 IR）+ 本地证书/密钥/状态目录。不再部署独立 `agentos-mcp-*` 进程（兼容期保留旧二进制用于回滚）。
- **【建议】**二进制名保持 `touchpointd`（与部署脚本/文档/运维习惯一致，避免触发 R-10 改名）；`cmd/agentos-anchor` 仍是离线构建/校验工具，不部署到锚主机（或仅运维期使用）。

### 7.2 systemd / Windows 计划任务 / 手机脚本（【建议】）

| 形态 | 现状（已核实） | 单进程后（建议） |
| --- | --- | --- |
| Linux systemd（arch-host） | 两个 unit：`agentos-touchpoint.service` 依赖 `agentos-mcp-osops.service`（`deploy/arch-anchor/agentos-touchpoint.service:3-4,13`、`agentos-mcp-osops.service:13`） | 只保留 `agentos-touchpoint.service`（`ExecStart=/opt/agentos/bin/touchpointd -config /etc/agentos/touchpoint.json`，`Restart=always`）；删除/停用 MCP unit 的依赖；保留现有沙箱加固指令（`NoNewPrivileges`、`ProtectSystem=strict`、`ReadWritePaths=/var/lib/agentos` 等）；如启用 `osops.restart_unit`，仅在 sudoers 加精确 `systemctl restart <unit>` 规则，不放开通配 |
| Windows 计划任务（win10-host） | 两个任务：`AgentOS-Win10DesktopMCP` 与 `AgentOS-Win10Touchpoint`，Interactive/Limited（`deploy/win10-anchor/install.ps1:40-46`） | 只保留 `AgentOS-Win10Touchpoint`（Interactive、RunLevel Limited、AtLogOn），**必须在交互式桌面会话（session 1）运行**，不能改为 Windows 服务（session 0 不能截屏/注入，`deploy/win10-anchor/README.md` §4）；旧 MCP 任务停用并保留为回滚入口，验收后再决定删除 |
| 手机 ARM chroot | `start-anchor.sh` 幂等拉起 `run-anchor.sh`；`run-anchor.sh` 同时守护 `agentos-mcp-armops` 与 `touchpointd`（`deploy/arm-anchor/run-anchor.sh:11-25`）；cron `@reboot`（`deploy/arm-anchor/README.md` §3.2） | `run-anchor.sh` 只守护单个 `touchpointd`；仍以 `agentos-tp` 账号、`setsid nohup`+cron `@reboot`；内存设置保留 `GOMAXPROCS=1`/`GOMEMLIMIT`；删除 `agentos-mcp-armops` 启动逻辑与二进制（保留备份用于回滚） |
| hub-b simcloud | 两个 systemd unit（`agentos-mcp-simcloud` + `agentos-touchpoint-simcloud`，`deploy/simcloud/README.md` §3）；状态文件 `/var/lib/agentos/simcloud/state.json` | 单个 `agentos-touchpoint-simcloud.service`，配置启用 `builtin_tools.simcloud` 指向同一状态文件；不触碰同机 IT 核/星桥/Temporal；状态文件继续外置 |

### 7.3 会话与可达性要求（【建议】）

- **【建议】**锚必须运行在能触碰到目标的会话上下文：Linux systemd 系统服务可访问 `/proc`/`/sys`/系统 D-Bus/文件/网络，但 Linux 图形桌面（X11/Wayland）需要用户会话（`systemd --user` 或桌面会话内启动）且有 `DISPLAY`/`XAUTHORITY`/Wayland 权限，否则桌面工具必须 fail-closed 报不可用；Windows 必须交互式桌面会话（当前 win10 计划任务已是 Interactive，保持）；手机 chroot 的 `/proc` 受 `hidepid=2` 限制（`deploy/arm-anchor/README.md` §2），工具/感知器只能在自身权限可见范围内给出 `pid_file_present_unverified` 等降级状态，不能假装全量。
- **【建议】**网络可达性：外部 MCP 上游、目标 HTTP API、星核地址（mTLS）需在锚所在网络可达；跨主机/跨安全域/不同账号场景由外部 MCP 上游承载（用户方向 4），仍遵循每锚独立 `owner_dept`/`scope` 与 mTLS 身份。

### 7.4 状态外置与进程可随时重启（【建议】）

- **【建议】**所有业务状态继续外置：`data_dir/touchpoint.db`（bbolt，游标/未确认队列/事件日志/幂等表/回执/KV，`touchpoint/store.go`、`touchpoint/touchpoint.go:124-127`）、`skills.store_dir` 不可变历史（`touchpoint/skills.go:173-272`）、`key_file`、桌面审计文件、simcloud 状态文件。内置工具不得把关键状态只放进程内存：建议 `osops.restart_unit` 的 10 分钟幂等缓存（现状在 MCP server 内存 map，`osops/mcpserver/server.go:622-671`）迁入持久化 KV 或改为依赖 PEP 幂等表 + `idempotency_key`（核侧已传递幂等键，`touchpoint/pep.go:389-394,501-508`）；simcloud 继续写状态文件；熔断/限速等可重建易失状态允许丢失并在重启后归零（与 DEC-130 易失清单口径一致）。
- **【建议】**重启恢复路径不变：进程启动后通道重连、manifest 重签上报、事件按游标续传、核侧启动对账扫描未闭环步骤（既有 `App.FindUnclosed...`/`ReconcileStep` 路径，`system-design.md` §3.6 对账表）；写操作两阶段意图/结果（见 §2.4）保证崩溃窗口可查。

### 7.5 升级耦合（【建议】）

- **【建议】**内置工具随二进制升级：工具实现、契约默认值、`tool_version` 与 `touchpointd` 同版本；二进制升级后清单重签、核侧重新注册；涉及工具契约/输入 schema 变化的升级要走兼容检查（同工具名不能破坏旧 skill 包；否则 `tool_version` 升 + 新工具名/迁移说明）并先在预发/单锚验证。
- **【建议】**IR 工具随 skill 包升级：独立于二进制，经 `anchor skill pack` 签名、`skills.current`/`source_dir` 热载与历史版本保留，可随时回退旧版本（`touchpoint/skills.go:173-272`、`touchpoint/skills_publish.go:85-129`）；IR 工具契约与 `manifest.json` 一起签名。
- **【建议】**外部 MCP 上游独立部署与升级：锚只在连接/重连/发布时发现工具与契约变化，不自动切换上游版本；第三方上游升级若工具契约变化，核侧清单校验/审批恢复按既有规则拦截。

## 8. G 迁移步骤（四锚 + 迁移期并存）

> 说明：以下为【建议】的迁移操作与验收/回滚口径；本设计刀不执行任何部署、不启动任何进程、不改动任何 VM 或本机锚任务。

### 8.1 通用两阶段切换与并存规则（【建议】）

1. **阶段 0（准备）**：备份旧二进制、配置、unit/任务定义、skills 目录清单与公钥指纹；准备新二进制（同 OS/ARCH，`CGO_ENABLED=0`）；确认旧配置/新旧工具契约快照（`tools/list` 或 manifest 导出）用于逐工具比对。
2. **阶段 1（换二进制，保留旧拓扑）**：只替换 `touchpointd` 二进制，配置保持 `mcp_server_url` 指向旧 `agentos-mcp-*` 进程。验证新二进制单源兼容路径与旧版行为一致（manifest 工具/契约/源名、事件、心跳、只读查询、审计）。
3. **阶段 2（切配置，停旧 MCP）**：配置启用对应 `builtin_tools`（或 `ir_tools`/`mcp_upstreams`），清空/移除 `mcp_server_url`，确保同一锚内**不要同时启用同名来源**（同名工具冲突会 fail-closed）；停用并禁用旧 `agentos-mcp-*` unit/任务/守护分支；重启锚；验证工具清单同名同契约、无重复工具、单一进程、`/readyz`、技能加载、事件/审计/对账；最后删除或保留旧进程为禁用备份。
4. **并存期规则**：不同锚可处于不同阶段，核侧看到的都是同一 `tp.v1` 协议与相同工具名，跨锚无差异；同一锚内阶段 1 允许双进程（旧 MCP + 新 touchpointd），阶段 2 后只允许单进程；回滚只需逆序（恢复旧配置/二进制 + 重新启用旧 MCP unit/任务），旧 MCP 二进制在兼容窗口内保持可运行。

### 8.2 arch-host（192.168.5.230，Linux Arch，systemd，只读影子期）

- **【已核实】**现状：配置 `deploy/arch-anchor/touchpoint.json`（`mcp_server_url=http://127.0.0.1:18086/mcp`、`mcp_server_name=osops`、7 个只读 `tool_contracts`、5 个只读 skill、3 个事件源：`os-systemd`/`os-journal`/`os-mem`）；两个 systemd unit；`agentos-mcp-osops -readonly`；`agentos-tp.sudoers` 空；部署路径 `/opt/agentos/bin/touchpointd`、`/etc/agentos/touchpoint.json`（`deploy/arch-anchor/README.md`）。
- **【建议】迁移步骤**：
  1. 构建/拷贝新 `touchpointd` 到 `/opt/agentos/bin/touchpointd.new`，保留旧二进制与配置/unit 备份；`systemctl stop agentos-touchpoint.service` 后原子替换并启动（阶段 1，先不改配置）。
  2. 验收阶段 1：`GET /api/registry`/本地 `/readyz` 显示工具 7 个、技能 5 个、事件源 3 个与旧一致；只读任务/命令走旧 osops 仍成功；审计链 valid。
  3. 阶段 2 改 `/etc/agentos/touchpoint.json`：删除/清空 `mcp_server_url`；保留 `mcp_server_name: "osops"`；加 `"builtin_tools": {"osops": {"enabled": true, "read_only": true, "allowed_units": ["sshd.service"], "allowed_restart_units": []}}`；保留 `tool_contracts`（7 个只读工具）与 `sources` 不变；`systemctl disable --now agentos-mcp-osops.service`（先停 MCP 再重启 touchpoint，避免旧进程残留）。
  4. 验收阶段 2：只存在一个 `touchpointd` 进程；`/readyz` 200（含 tools 检查）；7 个工具名/契约与迁移前逐项一致；`osops.restart_unit` 不在清单（等价旧 `-readonly`）；通过核下发只读任务/命令验证 `unit_status`/`failed_units`/`query_journal`/`disk_mem_status` 等返回与旧实现语义一致；事件源正常产事件、无子进程调用（可用进程/审计观测验证）；核对本地审计与核侧回执对账、审计链 valid；确认 osops 只读实现已切到 D-Bus/文件路径（若实现刀尚未完成该替换，需要单独验收其回退策略，见 §10）。
  5. 回滚：恢复旧二进制与配置备份，`systemctl enable --now agentos-mcp-osops.service`、重启 `agentos-touchpoint.service`；核对清单与事件恢复。

### 8.3 手机 ARM（192.168.31.101，ssh 别名 `mi6_open`，Ubuntu 18.04 chroot，非 systemd）

- **【已核实】**现状：`deploy/arm-anchor/touchpoint.json`（`mcp_server_url=http://127.0.0.1:18086/mcp`、`mcp_server_name=armops`、6 个只读 `tool_contracts`、6 个只读 skill、3 个事件源：`arm-mem`/`arm-power-net`/`arm-cron`）；`/opt/agentos/bin/agentos-mcp-armops` 与 `touchpointd` 由 `run-anchor.sh` 守护，`start-anchor.sh` + cron `@reboot` 拉起；账号 `agentos-tp`（adm、aid_inet）；`/proc` hidepid=2；`/bin/df` 是唯一子进程（`deploy/arm-anchor/README.md`、`armops/armops.go:317-331`）。
- **【建议】迁移步骤**：
  1. 交叉编译 Linux/arm64 新 `touchpointd`，通过 `mi6_open` 传到 `/opt/agentos/bin/touchpointd.new`，备份旧二进制/`run-anchor.sh`/`touchpoint.json`/`agentos-mcp-armops`；不触碰 EasyTier/网络配置/路由（维持 `deploy/arm-anchor/README.md` §3.4 红线）。
  2. 阶段 1：停 supervisor → 替换二进制 → 启动，配置暂不改；通过 ssh 验证 `ps` 两个旧进程仍工作、6 工具/6 技能/3 事件源、只读查询与事件、`/readyz`。
  3. 阶段 2：改配置删除/清空 `mcp_server_url`，保留 `mcp_server_name: "armops"`，加 `builtin_tools.armops.enabled=true, read_only=true`（白名单与原硬编码一致：日志 `syslog/auth/daemon/charge/ddns/aria2`、服务 `cron/ssh/rsyslog/easytier-core/xray`）；更新 `run-anchor.sh` 只守护 `touchpointd`（删掉 `start_mcp` 逻辑与 `MCP_PID`）；停 supervisor 后重启，移除/备份 `agentos-mcp-armops`；cron `@reboot` 保持调 `start-anchor.sh`。
  4. 验收阶段 2：仅 1 个 `touchpointd` 进程（`ps` 核对）；`agentos-tp` 非 root、无 sudo；6 工具契约/名称一致且全部只读；`mem_disk_status` 不再调用 `/bin/df`（直读 statfs，验证方法：无 df 子进程/行为一致）；hidepid 下 `proc_list`/`service_status` 降级语义与旧一致；事件 `arm-mem`/`arm-power-net`/`arm-cron` 正常；审计与核侧对账、`/readyz`、内存占用受控（GOMEMLIMIT 保留）。
  5. 回滚：恢复旧二进制、旧 `run-anchor.sh`、`agentos-mcp-armops` 与旧配置，启动 supervisor；验证两进程恢复。

### 8.4 本机 win10 桌面锚（Windows 10 本机，当前自启任务已禁用）

- **【已核实】**现状：运行时资产在 `var/win10-host/`（`bin/touchpointd.exe`、`bin/agentos-mcp-desktop.exe`、`certs/`、`skills-src/`、`skills/`、`screenshots/`）；配置 `var/win10-host/touchpoint.json` 对应 `deploy/win10-anchor/touchpoint.json`（`desktop.enabled=true`、`allowed_processes` 仅 notepad、影子 `desktop_input: shadow_read`、`mcp_server_url=http://127.0.0.1:18087/mcp`、`mcp_server_name=desktop`、5 个 `tool_contracts`、`desktop-window-poll` 事件源、2 个任务均已被禁用且保留可恢复，见事项已定状态与 `deploy/win10-anchor/install.ps1:22-45`、`deploy/win10-anchor/README.md`）。
- **【建议】迁移步骤**（离线替换，不主动启动锚/不重启自启）：
  1. 在仓库工作树构建新 `touchpointd.exe`（含 `desktop` 内置组），复制到 `var/win10-host/bin/touchpointd.new.exe`；备份旧 exe、配置、旧 `agentos-mcp-desktop.exe`。
  2. 修改 `var/win10-host/touchpoint.json`：移除 `mcp_server_url`（保留 `mcp_server_name: "desktop"`）；加 `builtin_tools.desktop.enabled=true`，并显式列出 `write_tools: ["desktop.mouse_click","desktop.type_text"]`（保持清单 5 工具与 `desktop_input` 的 `bound_tools` 有效；`shadow_read` 仍拒绝写操作）；`desktop` 段（白名单/区域锁/截图/限速/急停/审计）原样保留；`tool_contracts` 原样保留；`skills.current`/`shadow` 不变。
  3. 替换 `var/win10-host/bin/touchpointd.exe`；计划任务只保留 `AgentOS-Win10Touchpoint`（Interactive、Limited、AtLogOn，当前处于 Disabled，恢复时机由用户/后续运维决定）；`AgentOS-Win10DesktopMCP` 保持禁用作为回滚备份，验收后再由用户决定删除。
  4. 验收（需在用户授权启动真实桌面锚后执行）：进程列表中只有 1 个 `touchpointd.exe`、无 `agentos-mcp-desktop.exe`；计划任务列表只剩 `AgentOS-Win10Touchpoint`（运行态 Interactive/Limited）；`/readyz` 200（health 监听 `127.0.0.1:18089`）；manifest 5 工具/2 skill 与旧一致、`desktop-window-poll` 事件源保留；只读冒烟 `window_list`/`process_list`/`screenshot` 成功且领地外拒绝；写工具在 `shadow_read` 仍被拒 `shadow_mode_read_only`，急停 latch 拒绝、限速、领地外 `process_not_allowed`、TOCTOU/审计与旧行为一致；审计文件对账与核侧回执一致；**运行必须保持在交互式桌面会话（session 1）**，窗口关闭/会话切换时桌面工具 fail-closed。
  5. 回滚：恢复旧配置/exe/任务状态（`AgentOS-Win10Touchpoint` + `AgentOS-Win10DesktopMCP` 启用），删除新配置内置启用块；确认单进程替换不影响桌面权限/证书/技能文件。

### 8.5 hub-b 上的 simcloud 锚（VM2，192.168.5.230:2223）

- **【已核实】**现状：`deploy/simcloud/README.md` 给出的部署方案为两个 systemd 服务（`agentos-mcp-simcloud` 监听 `127.0.0.1:18083`，`touchpointd -config /etc/agentos/touchpoint-simcloud.json`）；状态文件 `/var/lib/agentos/simcloud/state.json`；data_dir `/var/lib/agentos/simcloud-tp`；3 个工具（`instance_create/list/terminate`）与 3 个 skill；`sources` 为占位 `alert-poll` 指向 `http://127.0.0.1:18083`；hub-b 同时运行 IT 核、星桥对端、Temporal（**不动**）。
- **【建议】迁移步骤**：
  1. 构建 Linux/amd64 新 `touchpointd`，拷贝到 hub-b 并备份旧二进制、配置、两个 unit、旧 `agentos-mcp-simcloud`；不触碰 `/etc/agentos/core*`、星桥配置或 core 进程。
  2. 阶段 1：替换 `touchpointd` 但保留旧配置/旧 MCP 服务；重启 `agentos-touchpoint-simcloud` 验证 3 工具/3 技能/占位事件源、状态文件读取、`/readyz` 与既有委派/意图链路。
  3. 阶段 2：配置删除/清空 `mcp_server_url`，保留 `mcp_server_name: "simcloud"`，加 `"builtin_tools": {"simcloud": {"enabled": true, "state_file": "/var/lib/agentos/simcloud/state.json"}}`；`sources` 改用锚内 simcloud 事件源（若实现刀已提供 `simcloud-inventory-poll`），否则先保留不依赖 MCP 进程的占位源；停用 `agentos-mcp-simcloud.service`（`systemctl disable --now`）并删除旧 unit（保留备份）；只保留 `agentos-touchpoint-simcloud.service`。
  4. 验收：`pgrep -a touchpointd` 单进程、无 `agentos-mcp-simcloud`；`/readyz` 200；工具 3 个名称/契约一致；状态文件连续（迁移前后 `instance_list` 结果一致、既有实例 ID/时间不丢不重）；3 个 skill 加载；`instance_create/list/terminate` 走 PEP 的权限/敏感度/审批（`instance_terminate` 仍不可逆 S2 审批）与幂等；占位/新事件源无报错；本地审计与核侧回执对账；确认 hub-b 的 IT 核/星桥/Temporal 未受影响（只读状态核对，不重启）。
  5. 回滚：恢复旧配置/旧二进制/旧 unit，`systemctl enable --now agentos-mcp-simcloud.service` 后重启 touchpoint；状态文件保持同一路径，无需迁移数据。

### 8.6 迁移期并存与冻结窗口（【建议】）

- **【建议】**迁移窗口内旧 `cmd/agentos-mcp-*` 二进制、旧配置模板、旧 unit 文件保留备份；文档标记为新代码默认不再部署，但兼容入口长期保留（见 §4.3）；新二进制在旧配置下必须能运行（阶段 1 门禁），从而使单锚切换可随时回滚而不影响其他锚。
- **【建议】**每迁移完一个锚，记录迁移前后 manifest 工具/契约差异、审计 valid、核侧注册 `warnings=0` 与只读/写（受控）冒烟证据；全部四锚验收通过后再评估是否删除旧 unit/任务与旧 MCP 二进制（由用户确认，不在本设计刀执行）。

## 9. H 与既有决定和文档的冲突与修订清单

> 说明：本刀按要求**不改既有设计文档正文**，只在此列清单；`system-design.md` 仅追加 §10 DEC-191 行，`roadmap.md` 仅追加本次进度补充/状态记录。下列「维持/修订/撤销」均为建议，待后续实现或文档回填刀执行。

| 编号 | 文档与位置 | 现口径（已核实） | 建议 | 理由 |
| --- | --- | --- | --- | --- |
| H-01 | `system-design.md:367`（§3.2.10 第 7 条 DEC-129）南向绑定结论 | 「维持 gRPC 双向流唯一绑定 + 触点侧 skill+MCP 工具层，不切换、不部分引入、不并行双跑；星核直连外部/系统 MCP 上游否决；全切换仅保留 D40 路径」 | **维持**南向绑定结论与星核不直连上游；**修订**措辞：MCP 工具层宿主在锚进程内（不再是独立常驻 MCP server 进程），MCP 仍是工具契约与内部暴露方式 | 用户 2027-01-02 方向 1；不改变 DEC-03 六项 0/6、D24/D40、星核只推理边界 |
| H-02 | `system-design.md:388`（§3.2.11 策略 3 聚合模式）、`:396`（开放问题多上游）、`roadmap.md:161`（R-12）、`:791`（§6.1.3 R-12） | 「聚合模式当前足够，R-12 暂不实现、不排期；维持单上游 + 聚合优先」 | **撤销** R-12「暂不实现、不排期」结论；改为「R-12 被 DEC-191 工具注册表吸收，`mcp_upstreams[]` 按只增不改实现」；聚合模式从「必须替代方案」降为「可选部署形态」 | 单进程多源注册表使多上游成为注册表一项；用户已定外部 MCP 上游长期正式能力、`mcp_server_url` 可选；继续「不排期」与方向矛盾 |
| H-03 | `system-design.md:373-390`（§3.2.11 核心判断与五条策略） | 「同一 `touchpointd` 二进制」；①星锚本体；②MCP 适配＝现成 MCP 优先/自写薄适配；③聚合模式；④老系统旁路；⑤版本收敛 | **维持**：同一二进制、老系统旁路、版本收敛；**修订**：②MCP 适配改为「内置工具组 + x-cli/IR 生成优先，现成外部 MCP 作为可选上游」；③聚合模式降为可选；成本表「② MCP 适配＝成本关键变量」改为「业务系统接入优先 IR 生成/现成上游」 | 单进程内置工具覆盖 OS/桌面/模拟云；IR 覆盖 OpenAPI/CLI；MCP 适配不再是每个系统必写的 Go server；对齐用户方向 2/3/4 |
| H-04 | `system-design.md:395`（§3.2.11 合规缺口，DEC-129 登记） | 「当前 MCP 客户端最小子集未发 2026-07-28 `_meta`/HTTP 头，接入第三方前必须先补合规」 | **修订/提前**：内置工具与 IR 工具不适用 MCP 合规；**外部 MCP 上游**（含第三方）在上线前必须补合规（`_meta`、`Mcp-Method`/`MCP-Protocol-Version`/`Mcp-Name`、版本校验、conformance 测试）或明确仅支持自控 legacy 上游 | 外部 MCP 上游从「条件能力」升级为「正式长期能力」（用户方向 4），review I-12（`system-review-r1.md:348`）由残余变为外部上游实现的前置条件 |
| H-05 | `system-design.md:1662`（§8.5 CTR-C-02 `mcp_server_url` 必填）、`:590`（§4.5 触点运行配置表）、`:866`（§5.4 MOD-19 必填列表） | `mcp_server_url` 为必填 | **修订**：改为可选；在 CTR-C-02 增加 `builtin_tools`、`ir_tools`、`mcp_upstreams[]` 可选字段说明与默认值（默认关闭/空）；同步 §4.5、MOD-19 | 用户方向 4；旧配置零改动兼容（只增不改） |
| H-06 | `system-design.md:2000`（§8.9 ERR-CFG-10） | `touchpoint: touchpoint_id|owner_dept|core_addr|data_dir|mcp_server_url is required` | **修订**：移除 `mcp_server_url`；新增 **ERR-CFG-32**（工具源配置校验：至少一个工具源、内置平台不支持、上游名/URL 非法、双字段冲突、IR 信任库缺失等） | 错误码只增不改；避免把「无工具源」误报成缺 `mcp_server_url` |
| H-07 | `system-design.md:1723-1731`（§8.5 CTR-C-06 MCP 工具契约与合并规则）、`:1707-1711`（CTR-C-04 skill 包格式）、`:701-703`（MOD-16/17/18） | 工具契约由 MCP 注解 + `tool_contracts` 合并；skill 包为 `manifest.json`/`SKILL.md`/`procedure.json`/可选 wasm；`mcp_server`/`mcp_tool_name` 记录 MCP 路由；触点工具层只有外部 MCP 客户端 | **修订**：补三类来源、合并优先级（内置下限只收紧；IR 签名包声明+确认；外部 MCP 注解+配置）、工具名保留命名空间与全局冲突拒绝；CTR-C-04 增可选 IR 文件（`.x-cli/ir.json`、`.x-cli/cli.json`、`workflows/*.yaml`）与 `ir` 声明块、签名要求；MOD-16/17/18 更新为内嵌工具宿主与直读感知 | 保持 `tp.v1`/字段不变，但文档主表必须反映新工具层与 skill 包格式，避免「DEC 有、主表无」 |
| H-08 | `system-design.md:158-170`（§2.5 触点架构）、`:846-869`（§5.4 MOD-16/17/18/19） | MCP 工具层指向独立 MCP server；MOD-17 感知器 `systemctl`/`journalctl` 子进程；MOD-19 装配初始化 MCP 客户端 | **修订**：§2.5「MCP 工具层与适配器」改为「锚内工具注册表（内置/IR/外部上游）+ 内嵌 MCP 宿主」；MOD-17 注明只读系统感知直读接口/D-Bus，去掉只读子进程；MOD-19 装配改为注册表 + 内置/IR/上游初始化，`/readyz` 增 `tools` 检查 | 单进程后这是实际架构；同时修正 review D-06 指出的文档与实现不一致 |
| H-09 | `system-design.md:369-397` §3.2.11 第 370-390 行以及全篇「MCP server 进程」隐含假设 | 成本与部署口径假设每锚有独立 MCP server | **修订**：全文涉及部署/端口/故障/权限的表述改为单进程内嵌工具宿主；四个 `cmd/agentos-mcp-*` 标注为兼容入口/独立上游实现（保留期见 §4.3） | 避免文档继续指导双进程部署 |
| H-10 | `docs/design/roadmap.md:640-652,716,788`（MS-13 条件项）、`:29` 依赖表 | MS-13 条件触发/未启动；DEC-03 六项 0/6；维持现行不切换 | **维持**条件触发/未启动与切换条件；**补注**：DEC-191 只改变工具层宿主与多上游能力，不触发 MS-13、不改变 DEC-129 南向绑定结论 | 用户明确 DEC-129 南向绑定结论不受影响，不要顺带改动 |
| H-11 | `docs/design/system-review-r1.md:46` D-06（成本模型/感知器口径） | 成本模型「仅配置不改代码」偏乐观；事件源新形态需 Go 感知器；MCP 适配合规缺口 | **修订**：成本模型②改为内置/IR 生成优先、外部 MCP 可选；事件源保留「新形态需 Go 感知器」但 OS/平台只读感知已内置；同步 §3.2.11/§8.5 | 单进程内置工具与 IR 改变接入成本结构，review 的偏差项需更新 |
| H-12 | `docs/design/system-review-r1.md:348` I-12 | MCP 2026-07-28 合规缺口，接入第三方前必须先补 | **修订**：限定为外部 MCP 上游前置条件并纳入实现刀验收；内置/IR 工具不适用；不再登记为「可延后残余」 | 外部上游已是正式能力，合规由可选残余变为该来源的上线门禁 |
| H-13 | `docs/design/system-review-r1.md:32` T-07、`:112` 通用星锚、`:157` 根信任边界、`:189,198` MCP 适配成本 | T-07 MCP 工具层标准接口；`:112` 同一 `touchpointd`+MCP server；`:157` VM root 可操作本机 MCP 工具；成本模型 | **修订**措辞：T-07 补「MCP 宿主在锚内」；`:112` 改为同一 `touchpointd` 二进制（内置工具编译在内）；`:157` **维持**「root 无技术防线」的结论并注明单进程不改变信任根、只减少独立进程；`:189,198` 同步成本模型 | 结论不变，证据链与措辞需与 DEC-191 一致 |
| H-14 | `docs/design/desktop-anchor-computer-use.md:295` LINT-04（`bound_mcp_server` 必须等于配置 `mcp_server_name`） | 单值绑定校验；`anchor/lint/rules_manifest.go:118-132` 同口径 | **修订**：`bound_mcp_server` 必须指向一个已启用的工具来源（`osops`/`armops`/`desktop`/`simcloud`/`anchor`/`ir`/上游名），且 `bound_tools` 全部属于该来源；旧配置保留 `mcp_server_name` 兼容 | 多内置组/IR/多上游后单一全局 `mcp_server_name` 不再能表达来源；不修订会误拒所有内置/IR 新包 |
| H-15 | `docs/design/desktop-anchor-computer-use.md:794,855`（八层第 1 层、TR-13 提到「touchpointd 与锚 MCP 进程」）及 `:23` 摘要 | 要求 `touchpointd` 与锚 MCP 进程均以专用非 root 账号运行、root 启动拒绝 | **修订**：改为「`touchpointd` 单进程运行在专用非 root/非管理员账号，启动拒绝 root/管理员」；TR-13/TR-14 的验证对象收敛为单二进制；八层其余各层**维持** | 单进程后不存在单独 MCP 进程；八层模型与 TR-13..TR-30 其余条款不变 |
| H-16 | `docs/design/desktop-anchor-computer-use.md:23,66`（锚侧权限模型）、`system-design.md` §10 DEC-146/147 | DEC-146 规定锚构建体系生成 MCP server 骨架；DEC-147 锚内交互闭环已在 `touchpoint/loop_*` 实现；DEC-187 感知工具由星锚提供并 MCP 化 | **维持** DEC-147（bounded_loop 执行仍在锚内，与单进程一致）与 DEC-187（工具契约/治理不变，宿主在锚内）；**修订** DEC-146 后续实现刀：scaffold 默认生成配置+skills（含 IR）而非每锚 Go MCP server；生成锚可把已生成 MCP 作为外部上游过渡 | 与用户方向 2/3 一致；不推翻既有交互闭环/感知工具契约 |
| H-17 | `docs/design/system-design.md:367,396` 与 `docs/design/anchor-followup-reconcile-response-whitelist.md` DEC-190 编号 | SD §10 最大 DEC-189；另有文档使用 DEC-190 | **记录**：本设计取 DEC-191（避免与 DEC-190 重号）；建议后续文档回填刀把 DEC-190 补入 SD §10 或明确编号归属（不在本刀改他人文档） | 防止决策编号冲突 |
| H-18 | 代码实现触点（非文档，列给后续实现刀） | `touchpoint/config.go:356-358` 强制 `mcp_server_url`；`touchpoint/health.go:74-110` 探活只用 MCP `Probe`；`touchpoint/skills_publish.go:225-233` 强制 MCP 工具非空；`touchpoint/mcp.go` 单一 `MCPClient`；`anchor/scaffold/deploy.go:59` 生成必填 `mcp_server_url`；`anchor/scaffold/scaffold.go:166-203` 生成 `cmd/<id>-mcp`；四个 `deploy/*` 双进程 unit/脚本/任务 | **后续实现刀修订**（本刀不改代码，见 §10 J 拆分） | 设计落地的必要代码触点，避免遗漏 |

## 10. I 风险与验收口径

### 10.1 风险与对策

| 风险 | 具体表现（现状证据） | 对策（建议） |
| --- | --- | --- |
| 失去进程隔离 | 内置工具与 PEP/通道/签名密钥同进程；工具 panic/死循环/内存暴涨会拖垮锚；逻辑缺陷可触及同地址空间状态（现状 `touchpoint/pep.go:343-510` 与 `channel.go:526-672` 同进程） | 工具 handler 窄接口不传密钥/存储/通道；每次调用独立超时+`recover`+并发信号量+输入/输出上限；事件/通道 goroutine 独立，命令用有界 worker 池；不可信扩展仅 wasm 沙箱/外部上游；高危操作按次子进程+独立降权；`GOMEMLIMIT`/systemd 内存限制 |
| 单点故障 | 一进程同时承担通道/感知/PEP/技能/工具/桌面；崩溃即全停 | supervisor 重启（systemd Restart/计划任务/手机循环）+ 状态外置 + 通道重连/事件续传/核侧启动对账；写操作两阶段意图/结果 + `in_progress` 占位；panic 隔离避免单工具导致整进程崩溃；README/运维文档明确监督与回滚入口 |
| 内置工具权限面扩大 | 所有内置能力都编译进同一二进制，即使默认不启用也在二进制内（攻击面）；配置错误可能放开写工具 | 默认全部关闭、显式启用；`read_only` 默认 true，写工具显式列出；内置契约下限不可被配置降低；平台不支持即拒绝启用；别名/保留命名空间防混淆；无通用 shell/自由 SQL；保留精确 sudoers/白名单/非特权账号/审计 |
| 领地/凭证越界 | IR 工具可能把任意 URL/命令/参数带入锚；凭证可能泄露到 argv/日志 | IR 校验与 linter 拒绝任意 URL/未声明命令；HTTP 主机白名单+禁重定向；CLI 绝对路径+SHA-256+固定 argv+`env_allowlist`；凭证只经 `CredentialProvider`，不进 `args`/IR/日志/审计；复用 `anchor/scaffold/cli_import.go` 的 sudo/解释器禁则与 `anchor/scaffold/audit_code.go` 脱敏 |
| 兼容性回归（已部署锚） | 旧配置只写 `mcp_server_url`；旧 skill 绑定 `osops.*`/`armops.*`/`desktop.*`/`simcloud.*`；`mcp_server_name` 仍被 LINT-04 使用 | 旧配置零改动兼容；内置源名/工具名沿用旧名；LINT-04 修订；`mcp_server_url` 长期保留；迁移两阶段先换二进制保留旧拓扑再切配置；四锚逐锚验收与回滚 |
| 兼容性回归（skill 包/审计） | 旧 skill 无 IR；新 IR 包需要验签；审计哈希链/字段不能变；PEP 写回执/幂等语义不能变 | IR 为可选能力默认关闭；旧包照常加载（不要求 IR/签名）；本地审计字段/哈希链不变；核侧审计不改；新增失败原因用既有短码归一化且不落敏感原文；旧 `procedure.json`/`bounded_loop` 路径不变 |
| 单进程调试与可观测退化 | 原来可分别看 touchpoint 与 MCP server 两个进程的日志/健康/重启；合并后定位与重启粒度变粗 | 保持结构化日志/OTLP 指标并按 tool/source 打标（沿用 `touchpoint/mcp.go:160-164` 指标语义）；`/readyz` 增 `tools` 分项；本地审计哈希链与核侧对账保留；单进程可用信号/HTTP 本地健康检查与 supervisor 重启恢复 |
| 可测性不足（门禁覆盖不到真实副作用） | 内置工具涉及 /proc、systemd、Windows 桌面、CLI 子进程；测试启动进程必须全停；本机无真实桌面输入权限 | 通过依赖注入把系统访问抽象为可伪造平台/FS/D-Bus/exec runner（现有 `osops.Runner`、`armops.FS`、`desktop.Platform` 模式，`osops/mcpserver/server.go:22-46`、`armops/mcpserver/server.go:21-31`、`desktop/service_test.go`）；IR 用 `httptest` + 临时假 CLI 脚本；进程类测试 `t.Cleanup` 杀进程并断言无残留；门禁 `scripts/check` 纳入新测试；桌面试用注入假平台，真实桌面冒烟另立授权测试 |
| 外部上游/第三方风险 | 2026-07-28 合规缺口（`system-review-r1.md:348`）；上游不可达/工具契约变化/恶意注解 | 外部上游前补 `_meta`/头/版本 conformance；每上游独立超时/健康/熔断、不可达 fail-closed、不自动切换；注解不可信、默认 `S3`/`IRREVERSIBLE_WRITE`；关键工具在 `tool_contracts` 显式声明 |
| 收益与复杂度失衡 | 一次改写完全部工具/脚手架/部署可能失控 | 按 J 的实现刀拆分：先注册表+只读内置与兼容配置，再 IR、桌面/写工具、多上游、迁移，每刀独立测试与门禁，保留旧路径直到验收 |

### 10.2 可判定验收条件（建议）

1. **AC-01 单进程**：迁移后的任一锚进程列表中 `touchpointd` 恰为 1 个、无对应 `agentos-mcp-*` 进程；`/readyz` 返回 200 且 `checks` 含 `storage`/`mcp`/`channel`/`tools` 均为 `ok`（或明确 `disabled` 口径固定）。
2. **AC-02 配置向后兼容**：仅含 `mcp_server_url`（无新字段）的旧配置在新二进制下可启动，`BuildManifest` 产出工具名/契约/源名与旧版逐项一致（除时间戳类字段）；`mcp_server_url` 与 `mcp_upstreams[]` 同时设置、无任何工具源、启用未支持平台内置组均启动失败并返回 ERR-CFG-32/明确错误码。
3. **AC-03 内置工具契约一致**：arch-host 迁移后工具清单与迁移前 7 个只读工具逐项同名、同 `side_effect`、同 `sensitivity`、同 `permissions`、同 `input_schema`；`osops.restart_unit` 在 `read_only=true` 下不出现在清单且调用返回 `unknown_tool`；写工具显式启用后仍必须走审批/幂等/审计，配置不能降低内置敏感度/副作用下限（负例测试断言启动拒绝）。
4. **AC-04 只读直读无子进程**：内置 `osops`/`armops` 只读工具及 `os_perceiver`/`arm_perceiver` 在测试中注入会失败的子进程 runner 仍能正常返回（证明不依赖 `systemctl`/`journalctl`/`df`/`free`/`pacman` 子进程）；`mem_disk_status` 经 statfs 返回与旧实现同口径；hidepid/权限不足时返回明确降级状态而非伪造全量。
5. **AC-05 IR 执行**：用 x-cli 格式的 `ApiSpec`/`Endpoint`/`CliSpec`/`CliTool`/`Workflow` fixture 加载成功；HTTP 工具对 `httptest` 服务完成请求并遵守主机白名单/超时/响应上限/禁重定向；CLI 工具以固定 argv、无 shell 执行、校验可执行哈希与路径、超时终止进程树、输出截断、凭证不出现在 argv/日志/回执；workflow 按顺序/`depends_on` 执行、正确解析 `$input`/`$steps`、任一步失败终止并按契约返回失败；不支持字段/越包路径/外部 `$ref`/未确认敏感度/未签名包均拒绝加载。
6. **AC-06 信任根**：official/system-owner/shared 签名包可验签并加载 IR；`--unsigned`/篡改摘要/未知 key/缺失信任库/过期 key 包拒绝加载；`tools` 清单不暴露未通过验签的 IR 工具；历史版本目录不可变保留且可回退。
7. **AC-07 多源与多上游**：两个外部 MCP 假上游同时启用时工具清单为并集、同名冲突启动失败；一个上游不可达时该来源失败不影响另一来源已存在工具、启动按 fail-closed 策略拒绝或标记不可用（口径固定并有测试）；`tool_contracts` 配置不能放宽内置下限；`mcp_upstreams[]` 每上游超时/健康/熔断独立。
8. **AC-08 通道不被工具阻塞**：注入一个阻塞/panic/超时的假内置或 IR 工具，并发下发命令时：该调用在配置超时内返回失败回执（`reason=tool_timeout`/`tool_panic`），其余只读命令正常回执，心跳/事件发送不中断，进程不退出，结束后 goroutine/进程无泄漏。
9. **AC-09 桌面锚**：Windows 单进程迁移后 5 个工具/2 个 skill/事件源与旧一致；只读冒烟成功；领外窗口拒绝 `process_not_allowed`、`shadow_read` 写工具拒绝 `shadow_mode_read_only`、急停 latch 拒绝 `local_estop`、限速拒绝 `local_rate_limited`、审计脱敏与对账与旧一致；任务确认为 Interactive/Limited 单任务；无 `agentos-mcp-desktop.exe` 进程。
10. **AC-10 四锚迁移验收**：arch-host、手机 ARM、win10-host、hub-b simcloud 各自按 §8 阶段 1/2 验收通过；simcloud 迁移前后 `instance_list` 状态连续、无重复/丢失实例；各锚核侧注册 `warnings=0`、审计链 valid、本地审计与核侧回执对账通过；每锚均有可执行回滚并演练（记录在迁移证据中）。
11. **AC-11 北向/审计兼容**：既有北向用例（任务/审批/审计/能力目录/控制台）不需要修改即通过；既有 `tp.v1` 协议测试通过；核侧 audit `record_hash`/旧记录解码不变；`ToolContract` 字段编号与 proto 无变更；旧 skill 包全量 linter 无新增误拒。
12. **AC-12 门禁与纪律**：实现刀中 `go -C <工作树> run ./scripts/check` PASS（含 gofmt/vet/test/checkimports/commentlint/commentlint --include-build/complexity/eval/run-demo）；新增/改动代码零注释；测试启动的子进程全部在测试结束前终止并断言无遗留；`go.mod`/`go.sum` 不因本设计刀改动（实现刀如需依赖须另行评审）。

## 11. J 实现刀拆分建议（只给建议，不实现）

> 每刀独立分支/worktree、可独立验收、保持旧路径可用；顺序按依赖从底到上，迁移放最后。每刀结束都跑 `go -C <worktree> run ./scripts/check`，测试启动的子进程全部回收。

| 刀 | 范围（建议） | 依赖 | 验收点（可核对） |
| --- | --- | --- | --- |
| K1 配置与工具源抽象 | 可选 `mcp_server_url`、新增 `builtin_tools`/`ir_tools`/`mcp_upstreams[]` 字段与校验（ERR-CFG-10 修订、ERR-CFG-32 新增）；抽 `tool.Registry` 骨架；把现有外部 MCP 客户端包装成第一个来源；`BuildManifest`/`PEP`/`readyz` 接入注册表但仅旧来源启用时行为不变 | 无 | 旧配置回归测试全过（manifest 工具/契约/源名不变）；新配置校验正负例；无工具源/双字段冲突/新工具源块未知字段拒绝（顶层 legacy 字段保持忽略）；`/readyz` 新检查项；文档不需要产品改动之外的变更 |
| K2 内置只读 OS/ARM 工具 + 直读系统层 | 平台文件注册 `osops`/`armops` 只读内置工具；Linux `/proc`/`/sys`/statfs/systemd D-Bus/journal 文件（及 journal D-Bus）直读；同步改造 `os_perceiver`/`arm_perceiver` 去掉只读子进程；`builtin_tools` 启用/只读默认/契约下限/冲突拒绝；配置迁移样例（arch/arm）与测试 fixture | K1 | 假 FS/D-Bus 单测与注入失败 runner 断言无子进程；arch/arm 配置加载后 manifest 与旧 7/6 工具逐项一致；禁用/不支持平台 fail-closed；事件源正常；PEP 路由内置工具通过统一授权链 |
| K3 IR 运行时（HTTP/CLI/workflow）+ 签名校验 | Go IR 结构（与 x-cli 最小集共用）、skill 包 `.x-cli/` 加载/校验/IR linter 新规则、HTTP 执行器（主机白名单/超时/响应上限/凭据注入/禁重定向）、CLI 执行器（固定 argv/哈希/路径/环境白名单/进程树/超时/输出上限/脱敏）、workflow 执行器（顺序/DAG/`$input`/`$steps`/失败语义/步数与时限预算）、`ir_tools.enabled` 与 `skillpack.Verify` 信任根验签、热载/历史版本/包摘要覆盖 | K1（K2 可并行，若 K3 需要复用系统读取无关） | AC-05/AC-06/AC-07 相关用例；x-cli fixture 全绿；未签名/篡改拒绝；热载后 `CapabilityManifestChanged` 与清单更新；旧 skill 包不受影响；不引入 cgo/Rust/新外部依赖（如需依赖另行评审） |
| K4 内置桌面 + simcloud + 写工具与桌面门合并 | 抽取/复用 `desktop.Service`、`simcloud.Cloud`；平台文件把 `desktop`/`simcloud` 注册为内置组（Windows 完整，Linux X11 尽力、Wayland 降级，其他平台 fail-closed）；桌面门留在 PEP 并测试 `estop/shadow/rate/territory/TOCTOU`；`osops.restart_unit` 写工具按次子进程+精确 sudoers/白名单+持久化幂等；simcloud 状态文件与锚内事件源；写操作两阶段意图/结果建议落地或明确沿用现有审计链方案 | K2、K3（桌面工具复用平台层，IR CLI 执行器可复用进程树/输出限额） | Windows 假平台/现有 desktop 测试适配全过；Linux 编译与假平台测试；desktop 负例（领外/影子/急停/限速/TOCTOU）保持；simcloud 迁移前后状态连续；写工具审批/幂等/审计/对账 |
| K5 外部多上游 + 2026-07-28 合规 | `mcp_upstreams[]` 多来源（独立连接/超时/健康/熔断/启停、名称/工具冲突 fail-closed、不自动切换）；第三方上游 `_meta`/`Mcp-Method`/`MCP-Protocol-Version`/`Mcp-Name` 与版本校验、conformance 用例；legacy `mcp_server_url` 兼容保持 | K1（可与 K2-K4 并行） | 双假上游隔离/冲突/失败测试；协议头与 `_meta` 断言；旧单上游行为不变；不可达 fail-closed；文档/配置样例 |
| K6 脚手架与部署模板收口 | `anchor new` 默认不再生成 `cmd/<id>-mcp` 与 Go MCP server（保留兼容开关/旧路径）；生成配置改为通用二进制 + `builtin_tools`/IR skills；生成锚既有策略/审计/CLI 执行语义迁入通用运行时；更新 `deploy/{arch-anchor,arm-anchor,win10-anchor,simcloud}` 为单进程模板与 README；`install.ps1` 只注册一个任务 | K2、K3、K4 | 生成物可被新二进制加载并 `touchpoint.Load` 校验；旧模板测试更新/新负例；部署模板单 unit/单任务/单守护；四锚配置 fixture 通过；文档同步 |
| K7 四锚迁移执行（运维刀，按锚拆分） | 按 §8 顺序迁移：arch-host → simcloud → 手机 ARM → 本机 win10 桌面锚；每锚执行阶段 1/2、验收、证据留档与回滚演练；保留旧二进制/旧 unit/旧任务至全部验收后 | K6 全部验收；每锚单独授权窗口；win10 需用户授权真实启动桌面锚 | AC-10 逐锚通过；每锚一份迁移证据（前后清单 diff、进程列表、审计 valid/对账、只读/受控写冒烟、回滚记录）；hub-b IT 核/星桥/Temporal 零变更；四锚统一单进程后由用户决定旧 MCP 兼容入口去留 |

**建议顺序理由**：先做 K1 建立兼容底座（不破坏旧锚）→ K2 只读内置（风险最低、覆盖 arch/arm 只读场景）与 K3 IR（覆盖业务系统 HTTP/CLI）→ K4 桌面/写工具（风险最高，需完整八层与桌面门）与 K5 多上游并行推进 → K6 收口脚手架/部署模板 → 最后 K7 逐锚迁移。每刀只交付一个可验证增量，避免一次改动同时触碰协议、工具、部署与四个锚。

## 12. 附：本刀未改动声明与验证口径

- **【已核实】**本刀只新增本文件（及生成的同名 HTML），在 `system-design.md` §10 末尾追加 DEC-191 行、在 `roadmap.md` 追加本次设计进度补充；未修改任何产品代码、`go.mod`/`go.sum`、既有设计文档正文、部署配置、单元/任务、证书或密钥。
- **【已核实】**本刀未执行部署、未连接/改动 hub-b（192.168.5.230:2223）或任何 VM、未启动星核 `agentd`、未启动任何锚进程、未修改本机计划任务/自启状态；不合并、不推送。
- **【建议】**门禁按仓库既有入口 `go -C <worktree> run ./scripts/check` 运行并记录结果；文档 HTML 按既有 `docsgen` 风格重建（`system-design.html`/`roadmap.html` 同步重建，新增本文同名 `.html`）。
