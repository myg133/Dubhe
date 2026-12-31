# 星锚多步聚合：步骤间结果引用与按 tag 聚合草稿（DEC-189）

> 状态：已实现（2026-12-31，分支 `feat/anchor-aggregate`；未部署）
> 依据：用户 2026-12-31 拍板「先补锚侧多步聚合」，要求确定性、离线、不引模型；代码文件零注释（DS NC-05）；不引新依赖；不改治理路径；不改已有文档。
> 关联：`docs/architecture-v7.md` §4A.6（D31–D39，第 9 条调用链路、第 10 条跨系统流程逐步执行每步走权限和审批）；`docs/design/system-design.md` CTR-M-01（`procedure.json` 由 mock 推理消费）、workflow/workflow_test、`touchpoint/skills.go`；`docs/design/desktop-anchor-computer-use.md` §2.1/§6.3（按 tag 合并多步 procedure 骨架的原始设想）、DEC-146/147。

## 1. 现状核实：多步 procedure 由谁执行

- `procedure.json` 在星锚侧只做加载与包完整性校验：`touchpoint/skills.go` 读取 `procedure_file`（经 `resolveWithinDir` 防越包），计算包摘要并随 `SkillDocument.ProcedureJson` 下发；星锚**不执行** procedure 步骤，锚侧 PEP 只执行收到的单次 `Command`。
- 星核侧执行路径（现行口径，未改）：
  1. `core/inference/mock.go` 读取 `SkillContext.ProcedureJSON`，按 `{{event.payload.x}}`、`{{requester.sub}}`、`{{intent}}` 等变量渲染出 `Decision.Steps`；只允许 `bound_tools` 且同触点工具。
  2. `core/orchestration/prepare.go` 的 `PreparePlan` 把 `Decision.Steps` 冻结为 `PlanStep`/`StepState`，写入 `Manifest` 与审计。
  3. `core/orchestration/workflow.go` 按顺序逐步执行：每步先 `PrepareStep`（`core/governance/step.go` 治理关口：权限、敏感度、预算、审批需求/审批凭证校验，计算 `args_digest`/`idempotency_key`），再 `ExecuteStep`（`AuthorizeCommand`、下发 `Command`、验签回执、写命令/回执/对账审计）。
  4. 因此多步 procedure 是**星核逐步过治理关口执行**，对应 `docs/architecture-v7.md` §4A.6 第 9 条调用链路与第 10 条「逐步执行；每步照常走权限和审批」。
- `DEC-147` 的「锚内交互闭环」是独立路径：`execution_mode:"bounded_loop"` 的功能面 skill 才走锚侧有界执行（`BoundedExecutionGrant`），B 部分尚未实现；普通 `procedure.json` 多步流程不进入该模式。DEC-146/147 文档未与现行代码冲突，本刀不触碰该模式，也不改变治理关口。
- 原 `docs/design/desktop-anchor-computer-use.md` §6.3 设想的「按 tag 合并多步 procedure 骨架」此前未实现，只做了「每个操作一个 draft skill」；本刀以默认关闭的开关补上骨架生成部分。

## 2. DEC-189（2026-12-31）

**DEC-189 星锚多步聚合（锚侧 step 结果引用 + 按 tag 聚合草稿骨架）**：

1. **执行落点不变**：多步 procedure 仍由星核编排逐步执行，每一步独立过权限、敏感度、预算、审批与审计；不引入锚侧多步执行器，不改变治理路径，不复用 DEC-147 `bounded_loop` 路径。
2. **步骤间结果引用**：`procedure.json` 的 `params` 字符串值允许 `{{step.<N>.result.<field>[...]}}`，其中 `N` 为 1 起的前置步骤序号（必须小于当前步骤序号），字段路径 1–4 段、每段 `[A-Za-z_][A-Za-z0-9_]{0,63}`、单个 token ≤ 96 字符、单步最多 16 处引用；仅允许前置且已成功的步骤，仅允许标量结果（string ≤ 1024 字节、number、bool）；只有纯单个引用保留标量类型，嵌入字符串按字符串化。仅向后引用在结构上无环；任何不满足条件或解析失败一律 fail-closed，在治理关口之前拒绝。
3. **执行侧解析**：`PrepareStep` 在调用治理 `PrepareStep` 之前解析引用并写回 `StepState.Params`（状态外置、可重启续跑、幂等）；随后治理以解析后的真实参数计算 `args_digest`、生成审批卡与审批凭证；每步仍独立下发 `Command`、验签回执并写审计。步骤成功回执的 `result_json` 以 ≤ 2048 字节的有效 JSON 摘录存入 `StepState.result_excerpt`，仅用于后续步骤引用。
4. **lint**：新增 LINT-29（引用语法/深度/数量/仅前置步骤、禁止自引用与向后引用），LINT-05/06/19 与 `{{step.*}}` 兼容；`step.*` 不再要求在 `manifest.inputs` 声明。
5. **导入器开关**：`anchor new --template openapi` 新增默认关闭的 `--aggregate-by-tag`；打开后按操作的首个 tag 确定性生成多步聚合草稿骨架（追加草稿，不改动现有每操作一个草稿的行为与产物字节）；分组 ≥ 2 个操作才生成，每组 > 12 步按顺序每 12 步分块；敏感度取组内最大 S0<S1<S2<S3；产物仍为 `status=draft`、`sensitivity_confirmed=false`、`sensitivity` 已按最大值填写，需人工裁剪确认；离线纯规则，不引模型、不解析响应 schema。
6. **主机白名单修复**：OpenAPI 草稿 `SKILL.md` 的主机白名单改用解析后的基址（`--base-url` 优先，其次 `servers[0].url`、Swagger `host`+`basePath`）；未传 `--base-url` 时不再输出空白主机。
7. **边界**：不引入新依赖；生成物保持纯 Go 标准库、零 cgo；代码零注释；不改已有文档/协议/治理关口；不部署、不动 VM。

## 3. 引用语法与限制

| 项 | 规则 |
| --- | --- |
| 语法 | `{{step.<N>.result.<field>[.<field>...]}}`，仅可写在 `procedure.json` 步骤 `params` 的字符串值中 |
| `N` | 1 起的步骤序号；必须满足 `1 <= N < 当前步骤序号`（当前步骤序号 = 0 基下标 + 1）；不允许自引用、向后引用 |
| 字段路径 | `result` 后 1–4 段；每段 `[A-Za-z_][A-Za-z0-9_]{0,63}`；仅对象成员访问，不支持数组下标 |
| 长度/数量 | 单 token ≤ 96 字符；单步最多 16 处引用；解析出的字符串值 ≤ 1024 字节 |
| 结果来源 | 只取前置步骤 `status=succeeded` 且 `result_excerpt` 非空；摘录必须 ≤ 2048 字节且为合法 JSON 对象 |
| 值类型 | 只允许标量：string / number / bool；对象、数组、null 拒绝；纯单引用保留类型（number 以 `json.Number` 透传），嵌入字符串按字符串拼接 |
| 失败语义 | 语法错误、非前置步骤、未成功、摘录缺失或非法、字段缺失、非标量、超长、超数量、同串混入非 step 模板变量、残留畸形 `{{` 一律 fail-closed，在治理关口之前拒绝 |
| 环 | 只允许引用更早步骤，引用图天然为有向无环（拓扑序即步骤序） |
| 状态存储 | `StepState.result_excerpt`（json `result_excerpt,omitempty`）；成功回执写入有界合法 JSON 摘录；任务视图在敏感度裁剪分支一并删除该字段 |

## 4. 执行侧解析与治理关口顺序

`core/orchestration/prepare.go`：`PrepareStep` → `applyStepReferences`（解析 `step.*` 引用，写回 `StepState.Params`）→ `a.Gov.PrepareStep`（治理关口，用解析后参数计算 `args_digest`/审批需求）→ 审批流程或 `ExecuteStep` → `AuthorizeCommand` → `Command`/回执/审计。

- 解析发生在治理之前，因此审批卡展示的是解析后的真实参数，审批凭证的 `args_digest` 绑定解析后参数，锚侧 PEP 与 `validateCommandReceipt` 的摘要绑定不变。
- 解析结果持久化到任务状态，重启/审批恢复后幂等（已无 `{{step.*}}` 的参数字节保持不变）。
- 每一步仍是独立的 `PrepareStep`/`ExecuteStep`，敏感度、权限、预算、审批与审计逐步骤执行，不因聚合绕过任何关口。
- 回执内容通过 `ExecuteStep` 成功分支写入 `result_excerpt`（`boundedResultExcerpt`）；`core/orchestration/stepref.go` 负责解析与 fail-closed 校验；`core/inference/stepref.go` 提供共享语法解析与限额常量。

## 5. lint 规则

| 规则 | 行为 |
| --- | --- |
| LINT-29（新增，error） | 解析每个步骤 `params` 中的 `step.*` 模板：必须符合 `step.<N>.result.<field>[...]` 语法、字段深度 ≤ 4、单 token ≤ 96 字符、N 必须落在 1..当前步骤前序数量内（禁止自引用/未来引用）、单步 ≤ 16 处；不满足即 reject |
| LINT-05（兼容） | 模板变量白名单继续允许根 `step`；`step.*` 仍需通过通用 token 语法并保留在内联命令/脚本字段禁止检查下 |
| LINT-06（调整） | 合法 `step.*` 引用不要求出现在 `manifest.inputs`；其余变量仍按原规则检查声明 |
| LINT-19（兼容） | 路径/ID 等敏感参数若传单变量 `{{step.1.result.instance_id}}` 仍满足「单一模板变量」类型安全要求 |
| 其他 | 步骤数 ≤ 12 不变（聚合草稿分块遵守）；`bound_tools` 含全部串联工具；draft 仍由 LINT-10 阻断直至确认 |

## 6. 导入器开关：`--aggregate-by-tag`

用法：`anchor new --kind business --template openapi --spec <file> --id <id> --system <sys> --dept <dept> --out <dir> --aggregate-by-tag`（配合 `--base-url` 可选覆盖基址）。

- 默认关闭；仅 `openapi` 模板接受该参数，其他模板使用返回退出码 2。
- 分组规则（确定性、离线、纯规则）：按操作的**第一个 tag**分组（`op.Tags[0]`）；无 tag 或 tag 为空的操作不参与聚合；同一 tag 组内保持 OpenAPI 路径字典序与方法顺序（`extractOperations` 既有顺序）；组内操作数 < 2 不生成；按 tag 字典序输出；组内 > 12 个操作时按顺序每 12 步分块，分块序号追加 `-2`、`-3`（末尾不足 2 步的残块跳过）。
- 命名与元数据：`skill_id = <tag 规范化>-aggregate[-分块序号]`（小写、非字母数字转 `-`、首字符非字母补 `t-`、截断 ≤ 64）；`category` 与附加 tag 为规范化 tag；`tags = ["openapi","draft","aggregate",<tag>]`；`permissions` 与 `bound_tools` 去重排序；`inputs` 为组内所有 `event.payload.<字段>` 并集；`sensitivity` 取组内最大值（S0<S1<S2<S3，非法值按 S3 fail-closed）；`side_effects` 含写操作时为可逆写并注明回滚/影子确认，全只读时为只读；`status=draft`（由既有 `Draft:true` 输出）、`sensitivity_confirmed=false`。
- 产物：一组多步 `procedure.json`（按操作顺序串联，每步 params 使用 `event.payload` 模板变量，未预置步骤引用；`SKILL.md` 明确说明 `{{step.<N>.result.<字段>}}` 语法与「每步独立过敏感度、审批与审计」，供人工按真实响应字段裁剪）；
- 不影响现有行为：关闭开关时无新增产物/告警；打开开关时逐操作草稿的 `manifest.json`/`procedure.json`/`SKILL.md` 字节与关闭时完全一致（仅追加聚合草稿与聚合告警）。
- 主机白名单修复：`parseOpenAPI` 在解析基址后把 `opts.BaseURL` 设为解析结果，`draftSkillMD` 与聚合 `SKILL.md` 的白名单引用解析后的基址；未传 `--base-url` 且 spec 带 `servers[0].url` 或 Swagger `host` 时不再输出空白主机，显式 `--base-url` 仍优先。

## 7. 验证范围

- 执行侧：`core/orchestration/stepref_test.go`（解析类型/嵌入/fail-closed 边界 + Temporal 工作流端到端：步骤 2 引用步骤 1 结果、写步骤独立审批凭证绑定解析后摘要、两步各自审计命令/回执）；`core/inference/stepref_test.go`（共享语法解析、mock 保留引用并拒绝非前置/畸形引用）。
- lint：`anchor/lint/step_ref_test.go`（合法多步引用全绿；未来引用、自引用、0 步号、深度超限、命名空间错误、超数量均被 LINT-29 拒绝）。
- 导入器：`anchor/scaffold/aggregate_test.go`（解析基址白名单与覆盖优先级；按 tag 聚合草稿的 draft/未确认/最大敏感度/工具与权限/步骤顺序；开关开启时逐操作草稿字节不变；聚合草稿确认前 LINT-10 拒绝、确认后全规则通过；开关限定 openapi 模板）。
- 门禁：`GOMAXPROCS=2 go -C <worktree> run ./scripts/check --race`，证据在 `var/anchor-aggregate-evidence/`。

## 8. 遗留与边界

- 经对账恢复（`reconcile` 路径）成功的步骤当前不写 `result_excerpt`；若后续步骤引用它，会在治理前 fail-closed 拒绝并报「no stored result excerpt」，需人工确认或在后续刀补齐对账回执摘录。
- 聚合草稿骨架不解析 OpenAPI 响应 schema，因此不自动把后续步骤参数改写成 `{{step.<N>.result.<字段>}}`；需人工按真实回执字段裁剪（骨架已在 SKILL.md 说明语法）。
- 多 tag 操作只按第一个 tag 归组；单操作 tag 组与无 tag 操作不生成聚合草稿。
- DEC-147 的 `bounded_loop` 锚侧有界执行路径仍按其独立设计推进，本刀不将步骤间引用接入该路径，也不改变其审批粒度。
- 本刀只新增文档文件（DEC-189 记录于本文），未修改既有设计文档；如后续需要把 DEC-189 同步进 `system-design.md`/`roadmap.md`，按其追加规则另刀处理。
