# 星锚 UI 视觉锚构建路径与桌面能力 Phase 2 第一刀

> 状态：已实现（2026-12-31，分支 `feat/anchor-visual-path`；未部署、未合并；已完成独立复核两轮返工）
> 依据：`docs/design/desktop-anchor-computer-use.md` DEC-146 §2.3.4（路径四 UI 视觉锚）、§3.2（桌面工具集与敏感度）、§3.4（进程级访问限定 `allowed_processes`、截图遮罩/裁剪、区域锁、TOCTOU）、§3.5（平台适配层）、§4（锚侧权限模型 TR-13..TR-30）、§6.3（Phase 2）；DEC-148..162 桌面拍板默认值；DEC-156（路径+哈希必填、Windows 强制 Authenticode）；DEC-189/DEC-190 仅沿用口径，不改变其实现。
> 约束：纯确定性、离线、不引模型；不引入新依赖（`go.mod`/`go.sum` 零改动）；代码文件零注释；不改动已有设计文档；已有 8 个模板与 OpenAPI/SQL/CLI 三条路径在不带新开关时产物字节保持零差异。

## 1. 本刀范围（Phase 2 已做部分）

- **新增 `anchor new --template ui`（kind business，显式面向 Windows 宿主）**：生成业务系统锚标准工程（MCP server、skill 包、`deploy/touchpoint.json`、`deploy/anchor-policy.json`、`deploy/install.ps1`、README），追加 UI 视觉锚只读桌面能力：
  - 工具：`desktop.window_list`、`desktop.process_list`、`desktop.screenshot`（READ_ONLY / S1，工具契约与 skill manifest 双重声明；无任何输入类工具）。
  - 进程级领地：`allowed_processes` 按绝对路径 + SHA-256 + Windows 嵌入式 Authenticode 签名 + 根进程启动时间/当前会话 + 用户 SID/完整性级别/提权状态 + 进程树/子进程允许列表核验。`signature.subject` 只接受 `CN=<值>`、`O=<值>` 或两者逗号组合（值内逗号在非 `CN=`/`O=` 段起始时保留，如 `O=Example ERP Co., Ltd.`），逐项按 CN/O 属性与证书 subject 精确全等匹配，不做子串匹配；Linux 无依赖，直接调用 `WinVerifyTrust` 与 `CertGetNameStringW`（CERT_NAME_ATTR_TYPE + OID 2.5.4.3 / 2.5.4.10），证书主体属性缺失或不符 fail-closed。**仅支持嵌入式 Authenticode 签名，目录签名 catalog 不支持并保持 fail-closed**（错误信息明确提示 embedded authenticode required）。可注入 `VerifySignature` 供确定性测试。
  - 进程身份与安全边界：根进程与子进程链必须与锚自身同用户 SID（不同 `target_user_mismatch`）、同完整性级别且不提权（高完整性/提权 `target_elevated`，低完整性 `target_integrity_mismatch`）；根进程启动时间必须为正并按 PID 首次核验后钉住（PID 复用拒绝）；`ProcessIdToSessionId`/进程令牌查询失败一律 fail-closed，不当作 0 放行；Windows 平台通过 `GetTokenInformation(TokenUser/TokenElevation/TokenIntegrityLevel)` + `ConvertSidToStringSidW` 查询，可注入假源。
  - 窗口归属与枚举：每次调用从窗口句柄解析 PID → 进程路径/哈希/签名 → 进程链；非白名单窗口、Cloaked/其他虚拟桌面窗口不进入 `window_list`（截图路径同样排除 Cloaked），非白名单窗口不进入 `process_list`；窗口/进程列表返回 `exe_name`、`exe_path_digest`、有界 `title_summary` 与 `title_digest`（不返回完整路径/标题）；枚举工具同样校验安全桌面、本地限速与区域锁。
  - 截图领地与跨屏区域锁：`desktop.screenshot` 按显示器矩形逐像素计算可见区域，只保留白名单可见窗口且位于 `region_lock.allow_displays` 允许显示器内的像素（空 `allow_displays` 默认仅主显示器 1，不再放行全部；生成配置显式写 `allow_displays: [1]`）；领地外默认 mosaic 打码、支持 crop；`display`/`scale` 参数与 schema 已声明并校验；越界 `window_id`/`display` 在取屏之前拒绝。
  - TOCTOU 复验：每轮尝试重新解析哈希/签名、进程实例（不复用首次 resolver 缓存）与显示器布局；取屏后二次枚举窗口，比对完整窗口集合、几何、客户区、可见/最小化/cloak 与置顶顺序（含非白名单窗口），并重新解析显示器布局、进程实例与安全属性、哈希/签名与安全桌面；任一变化丢弃本次取屏（未落盘）并有限重试一次，仍变化返回 `window_changed`。**已知残余（ABA）**：若非白名单覆盖窗口只在取屏瞬间出现、在第二次枚举前消失，两次布局摘要相同，覆盖像素可能进入返回 PNG；触发条件是敌对进程精确配合取屏时刻出现/消失且不改变持久窗口布局；影响是单帧截图可能包含该瞬时覆盖窗口像素；计划缓解为后续按窗口句柄直接抓取白名单窗口表面（仅取白名单窗口区域）或平台级窗口过滤，当前未声称彻底消除。
  - 本地急停、限速与审计：`desktop_estop.latch_file` 锁存即拒绝 `local_estop`；`local_rate_limit.per_minute` 滑动窗口强制执行，超限返回 `local_rate_limited`；每次工具调用（含急停、参数错误、哈希/签名/用户/完整性失败、安全桌面、越界、限速、平台不可用等拒绝）都追加 JSONL 审计，截图成功记录含 `sha256`、`bytes`、`width`、`height`、`region`、`visible_windows`、`visible_window_ids`、`masked_regions`、`masked_ratio`、`policy`。初始化阶段在审计路径已知时也写 `tool=desktop.init` 拒绝审计（NewDesktopService 校验/验签失败、glue 配置已解析但校验失败、配置 JSON 可解析且 `audit_file` 可读出）；**覆盖边界**：配置文件不可读或 JSON 非法导致无法确定 `audit_file` 时无法写初始化审计，此时仍返回归一化 `desktop_unavailable` 且不泄漏本地路径；审计写失败返回 `local_audit_failed` 并 fail-closed；临时 PNG 在 `temp_ttl_ms` 到期后由定时器自动删除，不依赖后续调用清理。
  - 平台适配层：`DesktopPlatform` 抽象 + Windows 只读适配器（EnumWindows/GetWindowThreadProcessId/QueryFullProcessImageNameW/GetProcessTimes/ProcessIdToSessionId/令牌安全查询/EnumDisplayMonitors/DIB 截图/OpenInputDesktop/WinVerifyTrust）；非 Windows 平台一律 fail-closed `desktop_unavailable`。
  - 确定性测试：生成物自带可注入假窗口/进程/显示器/验签器测试，覆盖签名主体精确匹配与配置校验、初始化审计与审计失败、TOCTOU 竞态与重试、跨屏逐像素遮罩、空 `allow_displays`、越界目标取屏前拒绝、双窗口/裁剪遮罩、Cloaked 过滤、伪造子进程/跨会话/PID 复用/用户 SID/完整性级别/提权、拒绝审计、限速、TTL 清理、非 Windows 原因码与路径脱敏。
  - 基线 skill：`health`/`status`/`list` 之外新增只读 `desktop_sense@1.0.0`（S1，manifest 声明 `allowed_processes`），`anchor new` 自检按 `--with-desktop` 口径对全部基线 skill 跑 LINT-01..29。
- **默认关闭原则**：新能力只经 `--template ui` 触达；其他 8 个模板与 OpenAPI/SQL/CLI 三条路径生成字节不变；旧模板 `--with-desktop` 既有行为未改。
- **Windows 宿主部署自洽**：生成物路径统一为 `C:\ProgramData\AgentOS\<id>`（配置、数据、skill、截图、急停、审计、证书路径），占位 `exe_path` 固定为 `C:\Program Files\<system>\<system>-client.exe`；部署形态为 `deploy/install.ps1`（构建 `*.exe`、复制配置/skill、以 `LogonType Interactive` + `RunLevel Limited` 计划任务启动），不生成 Linux systemd 单元或 `/opt`、`/var/lib`、`/etc` 路径。`install.ps1` 在复制/构建前收紧目录 ACL：`icacls /inheritance:r` 关闭继承并移除继承 ACE，移除 Users 等宽泛组 ACE，`/grant:r` 仅保留 `SYSTEM`、`Administrators` 完全控制与运行账号 `Modify`；真实 `icacls` 证据显示目录树仅有这三项 ACE，`BUILTIN\Users` 不再有读取或创建权限。

## 2. 剩余部分与依据（Phase 2 未完成项如实登记）

| 项 | 状态 | 依据 |
| --- | --- | --- |
| X11 / Wayland 平台适配器（xdg-desktop-portal ScreenCast/RemoteDesktop） | **Phase 2 未完成项**；生成物非 Windows 平台返回 fail-closed `desktop_unavailable` | DEC-146 §3.5/§6.3 将 X11/Windows 适配列入 Phase 2；本机为 Windows 无法验证 X11/Wayland，先在平台抽象层保留安全默认并如实登记未完成，而非声称 Phase 2 已全部完成 |
| 真实 Windows 桌面冒烟（真实窗口截图/遮罩/非白名单进程实测） | **未完成**；本机 Win10 桌面锚已由用户停掉，不启动或改动；生成物自检与测试使用可注入假窗口/进程源；已在真实 Windows 上对 `D:\Programs\pwsh\7\pwsh.exe` 验证 Authenticode 主体精确匹配与进程令牌/会话查询 | 任务硬约束「不触碰正在运行的服务」；Windows 桌面窗口/输入注入部分需在部署验收时完成 |
| ABA 瞬时覆盖窗口残余 | 已登记触发条件/影响/缓解计划，未消除 | 见第 1 节 TOCTOU 条目；在不改为按窗口抓取的前提下无法仅靠两次枚举消除 |
| Phase 3：输入工具（`window_focus`/`mouse_click`/`mouse_drag`/`mouse_scroll`/`key_press`/`type_text`）、会话级审批、本地写预算、高敏本地确认、TOCTOU 输入复验 | 未做（后续阶段） | DEC-146 §6.3 将输入工具与审批/预算/确认列在 Phase 3；本刀只做 Phase 2 第一刀，不扩大范围 |
| Phase 3.5 锚内交互闭环（DEC-147 `bounded_loop`）、证据包、星核多模态 fallback | 未做（独立路径） | DEC-147；任务约定「锚内交互闭环是独立路径，本刀不接入」 |
| Phase 4 三目标锚落地与影子模式放开 | 未做 | DEC-146 §6.3；本刀仅提供构建路径与只读基线 skill |

## 3. 独立复核返工落点（含第二轮七项）

| 复核项 | 修复位置 | 确定性测试 / 真实探针 |
| --- | --- | --- |
| 签名主体精确匹配 | `DesktopSignature` 归一化 + `desktopParseSubjectRequirement`/`desktopSplitSubjectParts`；Windows `CertGetNameStringW(CERT_NAME_ATTR_TYPE, OID)` 提取 CN/O 逐项全等；仅嵌入式 Authenticode，catalog 不支持说明 | 生成物测试 `TestUIDesktopSignatureSessionEstopAudit`；真实探针 `TestRealAuthenticodeSubjectProbe`（`pwsh.exe`：`O=Microsoft Corporation`、`CN=Microsoft Corporation`、组合均通过；错误/子串主体、未签名文件拒绝） |
| 初始化拒绝审计 | `NewDesktopService` failInit 写 `desktop.init`；`DesktopPeekAuditFile` + glue 配置校验失败审计；覆盖边界写入文档；审计写失败 fail-closed | `TestUIDesktopSignatureSessionEstopAudit`、`TestUIDesktopTargetSecurityAndCloakedAndInitAudit` |
| Windows 部署目录 ACL | `deploy/install.ps1` 使用 `icacls /inheritance:r` + 移除宽泛组 + `/grant:r`，仅 SYSTEM/Administrators Full + 运行账号 Modify | 真实 `install.ps1 -NoBuild -SkipTask` 连续两次执行 + `icacls` 输出（根与子文件仅三项 ACE，无 Users） |
| 目标进程用户/完整性 | `DesktopProcessDetail`/`CurrentSecurity` 新增 SID、完整性、提权；Windows 令牌查询；策略校验 root/child 用户与完整性/提权并给 `target_user_mismatch`/`target_elevated`/`target_integrity_mismatch` | `TestUIDesktopTargetSecurityAndCloakedAndInitAudit`；真实探针 `TestRealWindowsProcessSecurityProbe`（自身令牌/会话与 ProcessDetail 一致） |
| Cloaked 过滤 | `window_list` 与截图路径一致排除 Cloaked 窗口 | `TestUIDesktopWindowAndProcessListWhitelist`、截图测试断言 |
| TOCTOU 缓存复用/ABA | 每轮重新解析 hashes/resolver/displays；取屏后比对窗口、显示器、进程签名与安全属性并重新分类；ABA 残余如实登记 | `TestUIDesktopScreenshotTOCTOU`、`TestUIDesktopCrossDisplayRegionLockAndPrecheck` |
| 截图审计字段与 README 口径 | 审计补 `bytes`/`region`/`visible_window_ids`/`masked_regions`；README 去掉「放开输入能力」不实表述并说明无输入工具/签名格式/审计边界/ACL；本文同步 | 截图测试检查审计字段；`TestScaffoldUIAnchor` 检查 README/install 文本 |
| 上一轮七项（TOCTOU 主路径、跨屏区域锁、根进程会话/启动时间、TTL、非 Windows 语义与脱敏、部署形态、低危偏差） | 保持并扩展回归覆盖 | 原有测试全部保留并通过 |

## 4. 验证

- 生成物：`var/anchor-visual-path-evidence/ui-anchor-sample/erp-ui-anchor`（`anchor new --template ui` 生成，自检 `go build ./...`、`go test ./...`、`touchpoint.Load`、基线 lint 4/4 通过）；生成物 `go test -v` 全部通过；`anchor skill lint --strict --with-desktop` 0 error 0 warning；`go vet ./...` 通过。
- 真实探针：`authenticode-probe.log`（pwsh.exe 主体精确匹配/错误主体/未签名拒绝、本机令牌 SID/完整性/会话）；`acl-icacls.log`（install.ps1 收紧 ACL 后 `icacls` 结果）。
- 默认产物：`var/anchor-visual-path-evidence/hash-compare.txt` 记录 13 组（8 模板 + 3 路径 + 2 旧模板 `--with-desktop`）371 文件改动前后 SHA-256 逐文件一致，diff=0。
- 门禁：`GOMAXPROCS=2 go -C <worktree> run ./scripts/check` 与加 `-race` 各一次 PASS；零注释扫描 0 命中；`go.mod`/`go.sum` 零改动。
