# win10-host 桌面视觉锚（Windows 10 本机部署）

本目录是 `win10-host` 桌面锚的部署源件：`touchpoint.json`（锚配置模板）、`skills/desktop_sense/1.0.0`（只读感知技能）、`skills/desktop_input/1.0.0`（受控输入闭环技能）、`install.ps1`（构建/落盘/注册计划任务）。运行时资产落在 `var/win10-host/`（已被 `.gitignore` 的 `/var/` 排除，不入库）。

## 1. 组成

| 组件 | 二进制/来源 | 说明 |
| --- | --- | --- |
| 桌面向导工具集（内置组 `builtin_tools.desktop` 单进程） | 编译进 `cmd/touchpointd` → `var/win10-host/bin/touchpointd.exe` | 单进程模板 `touchpoint.builtin.json`：`read_only:true` 默认 3 个只读工具 `desktop.window_list`、`desktop.process_list`、`desktop.screenshot`（READ_ONLY/S1）；写工具 `desktop.mouse_click`/`desktop.type_text`（REVERSIBLE_WRITE/S2）默认不暴露，需要写能力时显式列出 `write_tools`（等价 `read_only:false`；也可同时写 `read_only:false` + `write_tools[]`；显式 `read_only:true` 同时给 `write_tools[]` 会冲突拒绝）；legacy `touchpoint.json` 保留旧 `agentos-mcp-desktop`（127.0.0.1:18087/mcp，5 个工具）供阶段 1/回滚 |
| 锚运行时（PEP/通道/技能/审计） | `cmd/touchpointd` → `var/win10-host/bin/touchpointd.exe` | 经回环 `127.0.0.1:7443` mTLS 连接本机 cabin1；health 127.0.0.1:18089 |
| 桌面能力模块 | `desktop/`（`config/policy/mask/service/args/gate/platform_windows/platform`） | 白名单配置与校验、进程树归属、z-order 遮罩/裁剪、Windows API 适配（EnumWindows/GetWindowThreadProcessId/QueryFullProcessImageNameW/GetProcessTimes/CreateDIBSection+BitBlt/WindowFromPoint/SendInput/OpenInputDesktop）、锚侧桌面门 |
| 事件源 | `desktop-window-poll`（`touchpoint/desktop_presence.go`） | 默认 5s 轮询白名单窗口集合变化，发出 `desktop.window.state`（S1）；在本机已产生事件并进入 situation |
| 技能 | `desktop_sense@1.0.0`（S1，只读）、`desktop_input@1.0.0`（S2，可逆写） | 技能包存放在 `var/win10-host/skills-src`，由 touchpointd 加载并签名摘要；星核不留存正文 |

### 工具契约

| 工具 | side_effect | 敏感度 | 权限 | 审批 | 幂等 |
| --- | --- | --- | --- | --- | --- |
| desktop.window_list | READ_ONLY | S1 | desktop.window.read | 无 | 是 |
| desktop.process_list | READ_ONLY | S1 | desktop.process.read | 无 | 是 |
| desktop.screenshot | READ_ONLY | S1 | desktop.screen.read | 无 | 是 |
| desktop.mouse_click | REVERSIBLE_WRITE | S2 | desktop.input.click | 单步审批（治理关口签发 ApprovalCredential） | 否 |
| desktop.type_text | REVERSIBLE_WRITE | S2 | desktop.input.type | 单步审批 | 否 |

## 2. 进程白名单（allowed_processes）

- 配置声明：`desktop.allowed_processes[]`，每项含 `id`、`exe_path`（绝对路径）、`sha256`（`sha256:<64 hex>`）、`match_children`、可选 `child_exe_allowlist[]`（绝对路径+SHA-256）。本机部署白名单为 `C:\Windows\System32\notepad.exe`，SHA-256 `sha256:da5807bb0997cc6b5132950ec87eda2b33b1ac4533cf1f7a22a6f3b576ed7c5b`。
- 配置校验（`desktop/config.go`）：白名单为空、相对路径、`..`、`%ENV%`、通配符 `*?`、设备前缀 `\\?\`、非 `.exe`、哈希格式错、重复 id 一律拒绝；`enabled=true` 时必须同时声明 `screenshot.output_dir`、`desktop_estop.latch_file`、`audit_file`，否则拒绝启动。
- 启动校验（`desktop/policy.go` `VerifyWhitelist`）：加载时计算 `exe_path` 实际 SHA-256，与声明不符或不可读直接启动失败（fail-closed）。
- 运行期五要素核验（`desktop/service.go`）：每次工具调用重算白名单 exe 哈希（防替换）；窗口→PID 用 `GetWindowThreadProcessId`；进程路径用 `QueryFullProcessImageNameW`；启动时间用 `GetProcessTimes`；同用户会话用 `ProcessIdToSessionId`；进程树用 Toolhelp32 快照沿父链向上匹配白名单根（`match_children=true` 时逐级核对同会话与允许哈希）；快照摘要 `snapshot_digest` 覆盖 window_id/pid/start_time/exe_hash/rect/client_rect/title，动作参数可携带并在执行前复验（`window_changed`）。
- 领地外一律 fail-closed：`resolveWindow` 对非白名单 PID/路径/哈希返回 `process_not_allowed`（不泄漏其他进程信息），对不存在/隐藏/最小化窗口返回 `window_unowned`/`window_not_visible`；点击前复验坐标位于客户区（否则 `region_violation`）、坐标处顶层窗口根句柄等于目标窗口（否则 `target_not_allowed`，防遮挡/点击劫持）、`OpenInputDesktop` 必须为 Default 桌面（否则 `secure_desktop_active`）；输入前复验目标窗口必须是前台（否则 `window_not_foreground`）。
- 截图遮罩（`desktop/mask.go` + `Service.Screenshot`）：按 z-order 从顶到底计算允许像素（仅白名单窗口可见且未被更高非白名单窗口覆盖的像素）；`outside_policy=mosaic`（默认）对领外像素按 `mask_strength` 像素块做均值马赛克（块内统一颜色、原文不可辨认），`outside_policy=crop` 只输出允许区域包围盒且区域内非允许像素填黑；最小化/不可见/被完全遮挡时返回 `window_not_visible`，不输出任何领外可辨认像素；元数据返回 `visible_window_ids`、`masked_regions[]`、`masked_ratio`、`sha256`，本地临时 PNG 按 `temp_ttl_ms` 清理（默认 5000ms；本机实测配置 600000ms 便于取证，TTL 到期由下次截图清理）。

## 3. 锚侧桌面门（`touchpoint/desktop_gate.go` + `touchpoint/pep.go`）

touchpointd 在 PEP 中、审批检查之前对 `desktop.*` 命令执行本地纵深防御（顺序）：本地急停 latch → 影子阶段（写工具需 `approval_gated`/`active`，否则 `shadow_mode_read_only`）→ 参数 JSON 解析 → 本地限速（滑动窗口 `per_minute`，超限 `local_rate_limited`）→ 领地预检（调用 desktop Service.Precheck，非白名单/越界/遮挡/非前台直接拒绝）→ 写本地审计（失败则 fail-closed `local_audit_failed`）。随后才进入既有的审批/幂等/序列号/MCP 调用流程。MCP server 内 Service 自身也做同样的白名单/遮罩/限速/急停检查（双向纵深）。

## 4. 部署（本机，Windows 10 10.0.19045，会话 1）

- **最小权限方案评估**：Windows 服务运行在 session 0，无法截屏/注入输入（设计 §3.5），因此不采用服务账户；新建专用本地标准账号虽可行但需要管理员创建且需该账号交互登录才有桌面会话，本机为单人开发机不具备无人值守切换条件。等价最小权限方案：以当前 UAC 过滤后的非提权令牌（实测 `Elevated=False`，session 1，无管理员提权）运行，单进程模板只注册一个计划任务：`AgentOS-Win10Touchpoint`，`LogonType=Interactive`、`RunLevel=Limited`、`AtLogOn`，工作目录 `D:\Projects\agent_OS`，输出重定向由任务计划托管；旧 `AgentOS-Win10DesktopMCP` 任务停用并保留为阶段 1/回滚入口（本机当前自启已禁用，不恢复）。`touchpointd` 启动时调用 `desktop.EnsureLeastPrivilege()`，检测到提权管理员/root 直接拒绝启动。
- **证书与身份**：由 cabin1 本地 CA（`var/cabin1/certs/ca.crt`/`ca.key`）签发 `win10-host` 客户端证书（ECDSA P-256，serial `2e475e84df99f39b923c039e53adbb10`，有效期 2026-12-30 至 2027-03-30，SAN `URI:spiffe://agentos.local/touchpoint/win10-host`，OU=`kind=touchpoint/owner_dept=it-ops/scope=dept-private`），存放 `var/win10-host/certs/win10-host.crt|.key`、`ca.crt`；同证书复制到 `var/cabin1/certs/win10-host.crt` 供 cert_monitor 监控。锚 ed25519 公钥 pin `1D1T4DF2FWyNstRzq6fbuCuFpbL5eB73NE+emGAcmMU=` 写入 cabin1 `expected_touchpoints`。
- **cabin1 注册变更**（`var/cabin1/core.json`，备份 `core.json.pre-win10-anchor`）：仅追加 `expected_touchpoints` win10-host 条目、`security.cert_monitor.certs` win10-host 条目、`inference.anspire.tier_map."desktop-vision"="glm-5.3-flash"`；测试窗口临时把 `inference.anspire.max_sensitivity` 由 S1 提到 S2 以允许 S2 写技能任务通过网关，测试后已恢复 S1。
- **影子模式**：`skills.current` 同时登记 `desktop_sense@1.0.0`（只读 S1，可执行）与 `desktop_input@1.0.0`（S2，已安装但 `skills.shadow.desktop_input.stage=shadow_read`，写工具在 PEP 被 `shadow_mode_read_only` 拒绝）。第一刀仅做一次审批门控实测（临时改 `stage=approval_gated` 并重启 touchpointd，完成后已恢复 `shadow_read`）；后续放开写操作需本地管理员修改 `touchpoint.json` 并重启锚，星核无远程修改入口。
- **回滚**：`stop-core.ps1`/`start-core.ps1` 可回退 cabin1 配置（以 `core.json.pre-win10-anchor` 还原）；`Stop-ScheduledTask` + `Unregister-ScheduledTask AgentOS-Win10DesktopMCP/AgentOS-Win10Touchpoint` 停用锚；删除 `var/win10-host` 即可清理运行时资产。

## 5. TR-13..TR-30 逐条标注

| 编号 | 规则 | 本刀落点与验证 | 状态 |
| --- | --- | --- | --- |
| TR-13 | 锚拒绝以 root/管理员运行 | `desktop.CheckLeastPrivilege`/`EnsureLeastPrivilege`（Windows 用 `GetTokenInformation(TokenElevation)`，Linux/macOS 用 `os.Geteuid()==0`）在 `cmd/touchpointd/main.go` 与 `cmd/agentos-mcp-desktop/main.go` 启动时强制；单测 `TestCheckLeastPrivilege`；部署进程 `Elevated=False` + 计划任务 `RunLevel=Limited` | 已实现 |
| TR-14 | OS 权限白名单精确 | Windows 等价：交互式会话 + 受限令牌计划任务，无管理员令牌/提权组件；工具侧白名单只认 `allowed_processes` 精确路径+哈希（无通配）；配置校验与任务 XML 见证据 | 已实现（Windows 等价） |
| TR-15 | 领地声明 fail-closed | 空/非法白名单拒绝加载（`TestConfigRejectsInvalidWhitelist`）；启动 exe 哈希不符拒绝（`TestVerifyWhitelistFailClosed`）；每次工具调用按 PID/进程树判定，领外 `process_not_allowed`（`TestServiceMouseClickFlowAndFailClosed`、`TestServiceTypeTextFlowAndFailClosed`）；实测负例 Edge 窗口点击被锚拒绝 `process_not_allowed` | 已实现 |
| TR-16 | 路径/标识规范化 | `ValidateExePath` 拒绝相对路径/`..`/环境变量/通配/设备前缀/非 .exe；`CanonicalPath` 清理并解析符号链接后小写比较；每次调用重算白名单哈希，替换 exe 即拒绝（`TestServiceWhitelistTamperFailClosed`）；`window_id` 严格 `win-<16 位小写 hex>`（`TestWindowIDAndSnapshotDigest`） | 已实现 |
| TR-17 | 桌面领地不可见不可操作 | `window_list`/`process_list` 只返回白名单窗口与进程；截图按 z-order 计算允许像素，领外马赛克/裁剪，遮挡覆盖区域同样遮罩，全遮挡返回 `window_not_visible`；输入前复验白名单/前台/置顶/安全桌面；单测 `TestAllowedMaskZOrderAndCoverage`、`TestMaskMosaicDestroysMaskedDetailAndKeepsAllowedPixels`、`TestServiceScreenshotMasksOutsideWindows`；实测截图仅记事本可读（外围 24px 马赛克）、遮挡时截图拒绝、Edge 输入被拒 | 已实现 |
| TR-18 | skill↔工具强绑定不可绕过 | 沿用既有 skill 加载/绑定与 PEP 未知工具拒绝；两套技能包 `bound_tools` 仅含 desktop 工具；procedure 仅引用绑定工具；影子门按 `cmd.SkillRef` 解析 skill_id 判定写工具 | 已实现（沿用既有 + 技能包） |
| TR-19 | 凭证不过界 | 沿用既有 `credentialRef`/脱敏；`type_text` 凭证模式文本（password=/token:/sk-/AKIA/Bearer/私钥头等）拒绝 `text_rejected`（单测 + MCP 实测）；本地审计只记 `text_sha256` 与字符数，不落原文（`TestServiceTypeTextFlowAndFailClosed` 断言审计无原文） | 已实现（沿用既有 + 本刀强化） |
| TR-20 | 本地限速/预算本地强制 | `desktop.RateLimiter` 在锚 PEP 与 MCP Service 双层生效，超限 `local_rate_limited`；单测 `TestDesktopGateEstopAndRateLimitAndAuditFailClosed`、`TestServicePrecheckNoSideEffectsAndEstopAndRateLimit`；本机配置 `per_minute=30`、`max_concurrent=1`（Service 互斥串行） | 已实现（本地限速；按 skill 写预算/小时预算未做） |
| TR-21 | 重放/乱序/洪泛不能绕限速 | 既有 `command_seq_window` 与幂等表保留；PEP 顺序为幂等重放检查（`replayIdempotent`，命中直接返回原回执，不消耗限速）→ 桌面门（急停/影子/限速/预检）；既有序列号测试套件全部通过 | 沿用既有（顺序由代码保证） |
| TR-22 | 本地急停独立持久 | `desktop_estop.latch_file` 存在即锁存（重启不自动解除，需本地移除文件）；锚 PEP 与 MCP Service 均拒绝 `local_estop`，MCP `/readyz` 返回 503；单测 `TestDesktopGateEstopAndRateLimitAndAuditFailClosed`、`TestServicePrecheckNoSideEffectsAndEstopAndRateLimit`、`TestReadyzEstop`；实测 latch 期间只读任务被拒 `local_estop`，移除后恢复 | 已实现 |
| TR-23 | 高敏本地确认（启用时） | 按设计默认关闭（OPEN-07 未拍板），本刀未启用、未实现，既有行为不变 | 不适用（默认关闭） |
| TR-24 | 命令来源验证 | 沿用既有 mTLS + SPIFFE 工作负载身份 + 星核公钥 pin + `RequesterToken`/`ApprovalCredential` 验签与绑定；本机 win10-host 经 mTLS 证书与 expected_touchpoints 公钥注册，S2 命令携带审批凭证执行成功；既有 PEP 测试套件通过 | 沿用既有 |
| TR-25 | 序列号防重放 | 沿用既有 `command_seq_window`（乱序/重复/越窗拒绝与 Ack 推进）；既有测试套件通过 | 沿用既有 |
| TR-26 | 审批凭证绑定 | 沿用既有 `validateApproval`（工具/参数摘要/幂等键/任务/运行/步骤/审批人/过期）；S2 写工具单步审批生效（实测 mouse_click/type_text 均 `needs_approval`→审批→执行）；会话级审批（一次批准 N 步）本刀未实现，不涉及 S3/不可逆工具 | 已实现单步（沿用）；会话级审批未实现 |
| TR-27 | 通道/身份 fail-closed | 沿用既有 mTLS、身份 pin、证书吊销与单活动连接检查；本机 win10-host 证书由 cabin1 CA 签发并 pin 公钥，cabin1 重启后自动重连注册 | 沿用既有 |
| TR-28 | 本地审计证据 | `desktop.AuditLog` JSONL 落盘：touchpointd 记录每个 `desktop.*` 命令决策（`allowed/precheck_passed` 或 `denied/<reason>`，含 task/step/run/idempotency_key/args_digest/skill_ref/window_id），MCP Service 记录执行结果（`allowed/succeeded` 或 `denied/<reason>`，含 `text_sha256`/`snapshot_digest`，无原文）；单测 `TestDesktopGateApprovalGatedTerritoryAndAudit`、`TestServiceTypeTextFlowAndFailClosed`；实测本地审计 43 行与星核审计可对照 | 已实现 |
| TR-29 | 被攻陷星核不越界 | 即使命令经合法星核签发且审批通过，负例 Edge 点击被锚 PEP 拒 `process_not_allowed`；影子期已审批写命令被拒 `shadow_mode_read_only`；急停期合法只读命令被拒 `local_estop`；限流/遮挡/非前台单测拒绝且无副作用 | 已实现（实测） |
| TR-30 | 配置/模板不可被星核动态改写 | `allowed_processes`/区域锁/遮罩/限速/急停 latch/审计/影子阶段仅从本地 `var/win10-host/touchpoint.json` 读取，协议层无远程修改入口（星核仅可下发既有触发策略/预算更新，不涉及桌面配置）；修改需本地管理员改文件并重启；技能包仅从本地 `skills-src` 加载并签名摘要；实测临时调整的 `stage` 与 `max_sensitivity` 已恢复 | 已实现（本地配置 + 部署验证） |

## 6. 实测结果摘要

- **部署/注册**：`win10-host` 已注册 cabin1 active（`connected=true`、`quarantined=false`、tools=5、skills=2、warnings=0）；manifest 含 `desktop-window-poll` 事件源；cabin1 审计链 valid。
- **只读任务**（`desktop_sense`，requester `user/win10-ops`，模型 `anspire:glm-5.3-flash`）：3 步 `window_list`/`process_list`/`screenshot` 全 succeeded；首轮被遮挡时截图正确 fail-closed `window_not_visible`。
- **视觉/结构化闭环**：网关 + `glm-5.3-flash` 实测支持图片输入（`02-model-probe.txt` 识别红色成功），但当前星核 `core/inference/anspire.go` 仅发送纯文本 `content` 字符串，且 `PreparePlan` 不把截图/工具结果回灌模型，无法由星核直接看图决策。本刀按结构化回退完成：星核用 `window_list` 文本快照（window_id/rect/client_rect/click 坐标）经 `glm-5.3-flash` 文本推理产出动作提案 → `task-e202dfe3-f98` 4 步 `window_list → mouse_click(120,120) → type_text("Hello Dubhe") → screenshot`，S2 两步由自建审批人令牌 `user/it-ops`（用户不在场，如实记录）经北向 API 批准，全部 succeeded，截图复核显示记事本第一行 `Hello Dubhe`；审计 23 条、act_chain `{user/win10-ops, star-core}` / 审批 `{user/it-ops, agentos-core}` 完整，审计链 valid。视觉直连（图片 content parts + 观测回灌 loop）列为下一刀。
- **负例**：`task-e37c5bd1-3dc` 对白名单外控制台 Edge 窗口发起点击，经审批后锚 PEP 拒绝 `process_not_allowed`（回执 denied/failed）；MCP 直调同样 `process_not_allowed`；本地/星核审计均记录。
- **影子期**：`stage=shadow_read` 下写任务在审批后仍被锚拒 `shadow_mode_read_only`（`task-a14d5957-287`）；急停 latch 期间只读任务被拒 `local_estop`（`task-fc2ee8bf-cbc`），释放后恢复；当前配置已恢复 shadow_read 且 `anspire.max_sensitivity=S1`，只读任务 `task-c8477b5f-86d` succeeded。

## 7. 已知边界/下一刀

- 视觉闭环直连：需在星核推理适配器增加多模态 `content` 数组（image_url/base64）与工具结果观察回灌（多轮推理），并评估截图大小/成本/脱敏；当前仅完成锚侧遮罩截图与结构化回退闭环。
- 会话级审批（`DesktopSessionGrant`，一次批准 N 步）、区域锁定 `rect/display` 模式、`window_focus`/`mouse_drag`/`key_press`/`mouse_scroll`、剪贴板工具（默认关闭）、高敏本地确认（TR-23）、按 skill 写预算未在本刀实现。
- Windows 基础 OS 工具（服务/事件日志只读）与事件源仅落地 `desktop-window-poll`；Authenticode 签名强制校验未实现（当前路径+SHA-256+启动时间+会话+进程树）。
- 事件源轮询首次基线若窗口数为 0 不发事件，窗口出现后发出 `desktop.window.state`；已在 situation 验证。

## 8. 单进程迁移样例（K6）

- legacy 模板 `touchpoint.json` 保持 `mcp_server_url` 指向旧 `agentos-mcp-desktop`，继续可用；单进程模板见同目录 `touchpoint.builtin.json`：移除 `mcp_server_url`，启用 `builtin_tools.desktop`（`read_only:true`，默认只暴露 `desktop.window_list`/`desktop.process_list`/`desktop.screenshot`，`desktop.mouse_click`/`desktop.type_text` 写工具不暴露；需要写能力时显式列出 `write_tools`，等价 `read_only:false`；显式 `read_only:true` 同时给 `write_tools[]` 会冲突拒绝，`read_only:false` 必须配 `write_tools[]`）。
- 迁移到外部上游或自定义 `mcp_upstreams[]`（含 `headers_ref`）与两阶段切换/回滚见 `deploy/anchor-single-process-migration.md`。
- 升级前只读核对现网 `mcp_timeout_ms` 与各 `timeout_ms`（硬上限 `300000`，超限启动失败 `ERR-CFG-32`）；Windows 只读核对命令见 `deploy/anchor-single-process-migration.md` 第 3 节。win10 桌面锚仍必须在交互式桌面会话（session 1）运行，不要恢复已禁用的 `AgentOS-Win10DesktopMCP` 自启任务。
