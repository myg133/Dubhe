# 星锚 UI 视觉锚构建路径与桌面能力 Phase 2 第一刀

> 状态：已实现（2026-12-31，分支 `feat/anchor-visual-path`；未部署、未合并；已完成独立复核九项返工）
> 依据：`docs/design/desktop-anchor-computer-use.md` DEC-146 §2.3.4（路径四 UI 视觉锚）、§3.2（桌面工具集与敏感度）、§3.4（进程级访问限定 `allowed_processes`、截图遮罩/裁剪、区域锁、TOCTOU）、§3.5（平台适配层）、§4（锚侧权限模型 TR-13..TR-30）、§6.3（Phase 2）；DEC-148..162 桌面拍板默认值；DEC-156（路径+哈希必填、Windows 强制 Authenticode）；DEC-189/DEC-190 仅沿用口径，不改变其实现。
> 约束：纯确定性、离线、不引模型；不引入新依赖（`go.mod`/`go.sum` 零改动）；代码文件零注释；不改动已有设计文档；已有 8 个模板与 OpenAPI/SQL/CLI 三条路径在不带新开关时产物字节保持零差异。

## 1. 本刀范围（Phase 2 已做部分）

- **新增 `anchor new --template ui`（kind business，显式面向 Windows 宿主）**：生成业务系统锚标准工程（MCP server、skill 包、`deploy/touchpoint.json`、`deploy/anchor-policy.json`、`deploy/install.ps1`、README），追加 UI 视觉锚只读桌面能力：
  - 工具：`desktop.window_list`、`desktop.process_list`、`desktop.screenshot`（READ_ONLY / S1，工具契约与 skill manifest 双重声明；无任何输入类工具）。
  - 进程级领地：`allowed_processes` 按绝对路径 + SHA-256 + Windows Authenticode 签名（`WinVerifyTrust` 与签名主体匹配，可注入验签器供确定性测试）+ 根进程启动时间/当前会话（首次核验后按 PID 钉住启动时间，防 PID 复用）+ 进程树/子进程允许列表核验；根进程与子进程缺签名、类型非 `authenticode`、主体缺失、哈希/签名/会话/启动时间不符、路径非法、白名单为空一律 fail-closed。
  - 窗口归属与枚举：每次调用从窗口句柄解析 PID → 进程路径/哈希/签名 → 进程链；非白名单窗口不进入 `window_list`/`process_list`；窗口/进程列表返回 `exe_name`、`exe_path_digest`、有界 `title_summary` 与 `title_digest`（不返回完整路径/标题）；枚举工具同样校验安全桌面、本地限速与区域锁。
  - 截图领地与跨屏区域锁：`desktop.screenshot` 按显示器矩形逐像素计算可见区域，只保留白名单可见窗口且位于 `region_lock.allow_displays` 允许显示器内的像素（空 `allow_displays` 默认仅主显示器 1，不再放行全部；生成配置显式写 `allow_displays: [1]`）；领地外默认 mosaic 打码、支持 crop；`display`/`scale` 参数与 schema 已声明并校验；越界 `window_id`/`display` 在取屏之前拒绝。
  - TOCTOU 复验：取屏后重新枚举窗口，比对完整窗口集合、几何、客户区、可见/最小化/cloak 与置顶顺序（含非白名单窗口），并重新校验哈希/签名、安全桌面；变化则丢弃本次取屏（未落盘）并有限重试一次，仍变化返回 `window_changed`。
  - 本地急停、限速与审计：`desktop_estop.latch_file` 锁存即拒绝 `local_estop`；`local_rate_limit.per_minute` 滑动窗口强制执行，超限返回 `local_rate_limited`；每次调用（含急停、参数错误、哈希/签名失败、安全桌面、越界、限速、平台不可用等拒绝）都追加 JSONL 审计，审计写失败返回 `local_audit_failed` 并 fail-closed；临时 PNG 在 `temp_ttl_ms` 到期后由定时器自动删除，不依赖后续调用清理。
  - 平台适配层：`DesktopPlatform` 抽象 + Windows 只读适配器（EnumWindows/GetWindowThreadProcessId/QueryFullProcessImageNameW/GetProcessTimes/ProcessIdToSessionId/EnumDisplayMonitors/DIB 截图/OpenInputDesktop/WinVerifyTrust）；非 Windows 平台一律 fail-closed `desktop_unavailable`，初始化错误由服务入口归一化为 `desktop_unavailable` 且不泄漏本地路径。
  - 确定性测试：生成物自带可注入假窗口/进程/显示器/验签器测试，覆盖 TOCTOU 竞态与重试、跨屏逐像素遮罩、空 `allow_displays`、越界目标取屏前拒绝、双窗口/裁剪遮罩、伪造子进程/跨会话/PID 复用、签名核验、拒绝审计与审计失败 fail-closed、限速、TTL 清理、非 Windows 原因码与路径脱敏。
  - 基线 skill：`health`/`status`/`list` 之外新增只读 `desktop_sense@1.0.0`（S1，manifest 声明 `allowed_processes`），`anchor new` 自检按 `--with-desktop` 口径对全部基线 skill 跑 LINT-01..29。
- **默认关闭原则**：新能力只经 `--template ui` 触达；其他 8 个模板与 OpenAPI/SQL/CLI 三条路径生成字节不变；旧模板 `--with-desktop` 既有行为未改。
- **Windows 宿主部署自洽**：生成物路径统一为 `C:\ProgramData\AgentOS\<id>`（配置、数据、skill、截图、急停、审计、证书路径），占位 `exe_path` 固定为 `C:\Program Files\<system>\<system>-client.exe`；部署形态为 `deploy/install.ps1`（构建 `*.exe`、复制配置/skill、以 `LogonType Interactive` + `RunLevel Limited` 计划任务启动），不生成 Linux systemd 单元或 `/opt`、`/var/lib`、`/etc` 路径。

## 2. 剩余部分与依据（Phase 2 未完成项如实登记）

| 项 | 状态 | 依据 |
| --- | --- | --- |
| X11 / Wayland 平台适配器（xdg-desktop-portal ScreenCast/RemoteDesktop） | **Phase 2 未完成项**；生成物非 Windows 平台返回 fail-closed `desktop_unavailable` | DEC-146 §3.5/§6.3 将 X11/Windows 适配列入 Phase 2；本机为 Windows 无法验证 X11/Wayland，先在平台抽象层保留安全默认并如实登记未完成，而非声称 Phase 2 已全部完成 |
| 真实 Windows 桌面冒烟（真实窗口截图/遮罩/非白名单进程实测） | **未完成**；本机 Win10 桌面锚已由用户停掉，不启动或改动；生成物自检与测试使用可注入假窗口/进程源 | 任务硬约束「不触碰正在运行的服务」；Windows 适配器与既有 `desktop/platform_windows.go` 同源逻辑，真实桌面验证需在部署验收时完成 |
| Phase 3：输入工具（`window_focus`/`mouse_click`/`mouse_drag`/`mouse_scroll`/`key_press`/`type_text`）、会话级审批、本地写预算、高敏本地确认、TOCTOU 输入复验 | 未做（后续阶段） | DEC-146 §6.3 将输入工具与审批/预算/确认列在 Phase 3；本刀只做 Phase 2 第一刀，不扩大范围 |
| Phase 3.5 锚内交互闭环（DEC-147 `bounded_loop`）、证据包、星核多模态 fallback | 未做（独立路径） | DEC-147；任务约定「锚内交互闭环是独立路径，本刀不接入」 |
| Phase 4 三目标锚落地与影子模式放开 | 未做 | DEC-146 §6.3；本刀仅提供构建路径与只读基线 skill |

## 3. 独立复核九项返工落点

| 复核项 | 修复位置 | 确定性测试 |
| --- | --- | --- |
| 截图 TOCTOU 泄漏 | `desktopWindowLayoutSignature` + `Screenshot` 取屏后二次枚举比对与有限重试，变化返回 `window_changed` 且不落盘 | `TestUIDesktopScreenshotTOCTOU`（失败闭环与稳定重试均覆盖） |
| 跨屏区域锁 / 空 `allow_displays` / 枚举锁 / 越界先拒 | `allowedDisplayRects`、`desktopDisplayMask`、`classifyWindows`、`resolveWindow`、`WindowList`、`Screenshot` 取屏前 display 校验 | `TestUIDesktopCrossDisplayRegionLockAndPrecheck` |
| Windows Authenticode 签名核验 | `DesktopSignature` 归一化（必需 required/authenticode/subject）、`currentHashes` 验签、Windows `WinVerifyTrust` + 主体匹配、可注入 `VerifySignature` | `TestUIDesktopSignatureSessionEstopAudit` |
| 根进程启动时间/会话 | `CurrentSessionID` + `desktopRootInstanceValid` + `pinRootInstances` 防 PID 复用；平台会话查询失败返回错误 | `TestUIDesktopSignatureSessionEstopAudit` |
| 拒绝审计与审计失败 fail-closed | 所有工具方法统一 `auditResult` 延迟审计；`appendAudit` 失败返回 `local_audit_failed` | `TestUIDesktopSignatureSessionEstopAudit` |
| 临时 PNG TTL | `saveScreenshot` 后 `time.AfterFunc(ttl, os.Remove)` | `TestUIDesktopRateLimitAndTempTTL` |
| 平台失败语义与路径脱敏 | 非 Windows 平台 `SecureDesktop=false` 且各操作失败为 `desktop_unavailable`；glue 初始化错误归一化且不带路径 | `TestUIDesktopSignatureSessionEstopAudit` |
| 阶段与部署口径 | 本文第 2 节如实登记 X11/Wayland 为 Phase 2 未完成项；生成物统一 Windows 宿主路径与 `deploy/install.ps1` | `TestScaffoldUIAnchor` |
| 低危偏差（路径/标题摘要、display/scale、本地限速、枚举安全桌面） | `exe_name`/`exe_path_digest`/`title_summary`、截图 schema/解析、`rateAllow`、枚举前 `SecureDesktop` 检查 | `TestUIDesktopWindowAndProcessListWhitelist`、`TestUIDesktopCrossDisplayRegionLockAndPrecheck`、`TestUIDesktopRateLimitAndTempTTL` |

## 4. 验证

- 生成物：`var/anchor-visual-path-evidence/ui-anchor-sample/erp-ui-anchor`（`anchor new --template ui` 生成，自检 `go build ./...`、`go test ./...`、`touchpoint.Load`、基线 lint 4/4 通过）；生成物 `go test -v` 全部通过；`anchor skill lint --strict --with-desktop` 0 error 0 warning。
- 默认产物：`var/anchor-visual-path-evidence/hash-compare.txt` 记录 8 个模板（216 文件）、SQL/CLI 带清单与 OpenAPI 既有开关（各 35 文件）改动前后 SHA-256 逐文件一致，diff=0。
- 门禁：`GOMAXPROCS=2 go -C <worktree> run ./scripts/check` 与加 `-race` 各一次 PASS；零注释扫描 0 命中；`go.mod`/`go.sum` 零改动。
