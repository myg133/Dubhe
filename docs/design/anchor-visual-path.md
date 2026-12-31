# 星锚 UI 视觉锚构建路径与桌面能力 Phase 2 第一刀

> 状态：已实现（2026-12-31，分支 `feat/anchor-visual-path`；未部署、未合并）
> 依据：`docs/design/desktop-anchor-computer-use.md` DEC-146 §2.3.4（路径四 UI 视觉锚）、§3.2（桌面工具集与敏感度）、§3.4（进程级访问限定 `allowed_processes`、截图遮罩/裁剪、区域锁、TOCTOU）、§3.5（平台适配层）、§4（锚侧权限模型 TR-13..TR-30）、§6.3（Phase 2）；DEC-148..162 桌面拍板默认值；DEC-189/DEC-190 仅沿用口径，不改变其实现。
> 约束：纯确定性、离线、不引模型；不引入新依赖（`go.mod`/`go.sum` 零改动）；代码文件零注释；不改动已有设计文档；已有 8 个模板与 OpenAPI/SQL/CLI 三条路径在不带新开关时产物字节保持零差异。

## 1. 本刀范围

- **新增 `anchor new --template ui`（kind business）**：生成业务系统锚的标准工程（MCP server 骨架 + skill 包 + `deploy/touchpoint.json` + `deploy/anchor-policy.json` + README），同时追加 UI 视觉锚的只读桌面能力：
  - 工具：`desktop.window_list`、`desktop.process_list`、`desktop.screenshot`（READ_ONLY，S1，无审批；工具契约与 skill manifest 双重声明敏感度）。
  - 进程级领地：`desktop.allowed_processes` 按绝对路径 + SHA-256 哈希 + 进程启动时间/会话 + 进程树/子进程允许列表核验；白名单为空、路径非法、哈希格式错误、重复 id、运行期哈希被替换一律 fail-closed。
  - 窗口归属：每次调用从窗口句柄解析 PID → 进程路径/哈希 → 上级进程链，非白名单窗口不进入 `window_list`/`process_list`，`desktop.screenshot` 指定非白名单 `window_id` 返回 `process_not_allowed`。
  - 截图领地：`desktop.screenshot` 只保留白名单进程可见窗口像素，领地外默认按 `mask_strength` 像素块打码（`outside_policy=mosaic`），可配置 `crop` 裁剪；`region_lock.allow_displays` 限定允许显示器；无允许像素返回 `window_not_visible`；安全桌面返回 `secure_desktop_active`。
  - 本地急停与审计：`desktop_estop.latch_file` 锁存即拒绝 `local_estop`；每次调用向 `audit_file` 追加 JSONL 审计（工具、决策、结果、原因、摘要、遮罩比例等，不保存原始像素）；临时 PNG 按 `temp_ttl_ms` 清理。
  - 平台适配层：生成物内置 `DesktopPlatform` 抽象与 Windows 只读适配器（EnumWindows / GetWindowThreadProcessId / QueryFullProcessImageNameW / GetProcessTimes / ProcessIdToSessionId / DIB 截图 / OpenInputDesktop），非 Windows 当前返回 fail-closed `desktop_unavailable`。
  - 生成物自带确定性测试：用可注入的假窗口/进程源覆盖双窗口遮罩、非白名单窗口拒绝、伪造子进程/跨会话子进程拒绝、区域锁、裁剪模式、白名单篡改、急停、本地审计与快照摘要；无需真实桌面即可在 `anchor new` 自检中通过。
  - 基线 skill：`health`/`status`/`list` 之外新增只读 `desktop_sense@1.0.0`（S1，绑定三个只读桌面工具，manifest 声明 `allowed_processes` 领地），`anchor new` 自检按 `--with-desktop` 口径对全部基线 skill 跑 LINT-01..29。
- **模板默认关闭原则**：新能力只经 `--template ui` 触达；其他 8 个模板与 OpenAPI/SQL/CLI 三条路径在任何既有开关组合下生成字节不变；`--with-desktop` 在旧模板上的既有警告行为未改动。
- **一份部署配置复用**：`deploy/touchpoint.json` 的 `desktop` 节与既有 `desktop.Config` 同构，生成物自带占位 `allowed_processes`（部署前替换 `exe_path` 与 `sha256`）并在警告与 README 中明示；`deploy/anchor-policy.json` 与 `tool_contracts` 供 `touchpointd` 与 PEP 复用。

## 2. 设计落点与口径

- 锚定对象是单个 C/S 客户端（`allowed_processes` 白名单 + 窗口区域），不是整台桌面；与 DEC-146 §3.4 一致。
- 敏感度按 S0–S3 分级：本刀生成的桌面工具全部只读 S1，工具契约（`tool_contracts`）与 skill manifest 同时声明 S1；写/输入工具属后续阶段，本刀不生成，不存在绕过审批的输入面。
- 视觉/Computer Use 为通用能力层：工具 schema、治理语义与错误码跨平台一致，平台差异仅在生成物 `desktop_platform_*.go` 实现层；Windows 适配器先落，其余平台默认 fail-closed。
- 锚侧纵深防御沿用既有方向：领地声明 fail-closed、skill↔工具强绑定与 LINT-18、本地急停、本地审计、拒绝高权限运行（`EnsureLeastPrivilege`）；星核侧治理关口不变。
- 未接入 DEC-147 `bounded_loop` 独立路径；未改动 OpenAPI/SQL/CLI 路径与星核侧治理代码。

## 3. 剩余部分与依据

| 项 | 状态 | 依据 |
| --- | --- | --- |
| Phase 3 输入工具（`window_focus`/`mouse_click`/`mouse_drag`/`mouse_scroll`/`key_press`/`type_text`）、会话级审批、本地限速/预算、高敏本地确认、TOCTOU 输入复验 | 未做（下一刀） | DEC-146 §6.3 将输入工具与审批/预算/确认列在 Phase 3；本刀只做 Phase 2 第一刀，避免扩大范围 |
| X11 / Wayland 平台适配器（xdg-desktop-portal ScreenCast/RemoteDesktop） | 未做（下一刀）；生成物非 Windows 平台 fail-closed `desktop_unavailable` | DEC-146 §3.5/§6.3；本机为 Windows 无法验证 X11/Wayland 适配，先在代码层保留平台抽象与 fail-closed 默认，避免交付不可验证实现 |
| 真实 Windows 桌面冒烟（真实记事本窗口截图/遮罩/非白名单进程实测） | 未做；本机 Win10 桌面锚已由用户停掉，不启动或改动；生成物自检与测试使用可注入假窗口/进程源 | 任务硬约束「不触碰正在运行的服务」「无法在真实桌面上验证的部分用可注入的假窗口/进程源做确定性测试」；生成物内置的 Windows 适配器与既有 `desktop/platform_windows.go` 同源逻辑，需在真实桌面部署时最终验证 |
| Phase 3.5 锚内交互闭环、证据包、星核多模态 fallback | 未做（独立路径） | DEC-147；任务约定「锚内交互闭环是独立路径，本刀不接入」 |
| Phase 4 三目标锚落地与影子模式放开 | 未做 | DEC-146 §6.3；本刀仅提供构建路径与只读基线 skill |

## 4. 验证

- 生成物：`var/anchor-visual-path-evidence/ui-anchor-sample/erp-ui-anchor`（`anchor new --template ui` 生成，自检 `go build ./...`、`go test ./...`、`touchpoint.Load`、基线 lint 4/4 通过）；生成物 `go test -v` 覆盖白名单过滤、非白名单 `process_not_allowed`、`window_not_visible`、双窗口遮罩/裁剪、区域锁、篡改哈希、急停与本地审计；`anchor skill lint --with-desktop` 0 error 0 warning。
- 默认产物：`var/anchor-visual-path-evidence/hash-compare.txt` 记录 8 个模板（216 文件）、SQL/CLI 带清单与 OpenAPI 既有开关（各 35 文件）改动前后 SHA-256 逐文件一致，diff=0。
- 门禁：`GOMAXPROCS=2 go -C <worktree> run ./scripts/check` 与加 `-race` 各一次，证据在 `var/anchor-visual-path-evidence/`；零注释扫描 0 命中；`go.mod`/`go.sum` 零改动。
