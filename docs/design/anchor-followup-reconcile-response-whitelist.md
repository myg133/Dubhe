# 星锚多步聚合收尾：对账恢复摘录与 OpenAPI 响应白名单（DEC-190）

> 状态：已实现（2026-12-31，分支 `feat/anchor-followup`，未部署、未合并）
> 依据：DEC-189（`docs/design/anchor-multi-step-aggregation.md` §8 遗留）、`docs/design/desktop-anchor-computer-use.md` §2.3.1 第 3 条；纯确定性、离线、不调用模型；零注释；不引新依赖；不改治理路径；不改已有设计文档。

## 1. 对账恢复步骤的结果摘录

- 正常执行成功（`ExecuteStep` 成功分支）继续以 `boundedResultExcerpt(receipt.ResultJson)` 写入 `StepState.result_excerpt`；全部既有校验不变。
- 对账恢复成功（`ReconcileStep` 的 `reconcile_status=executed` 且 `outcome=succeeded` 分支）新增写入 `StepState.result_excerpt`，来源仅为已验签、绑定校验通过的对账回执的 `result_json` 字段，不合成任何业务字段。
- 回执载荷口径：
  - 若对账回执 `result_json` 是原命令回执信封（JSON 对象且 `kind=command`），只取信封内 `result_json` 字符串并交给 `boundedResultExcerpt`；信封不完整、截断、非法 JSON 或缺少字符串 `result_json` 一律得到空摘录（fail-closed）。
  - 否则（如星桥对账直接携带原结果摘要）直接对回执 `result_json` 调用 `boundedResultExcerpt`。
- 既有全部限制保持：摘录 ≤ 2048 字节且为合法 JSON；后续引用解析仍要求摘录为 JSON 对象、仅标量（string 且 ≤ 1024 字节、number、bool）、仅前置已成功步骤、单步 ≤ 16 处引用、字段深度 ≤ 4；任何不满足在治理关口之前 fail-closed。
- 覆盖路径：任务内 `ReconcileStep` 与启动恢复 `ReconcileStartupStep`（均经 `ReconcileStep`）。
- 保持 fail-closed 的恢复路径：人工对账 `ResolveUnknown`（`resolution=executed`）只把步骤标为成功，没有可信回执可引用，因此不写 `result_excerpt`；后续步骤若引用该步骤，会在治理关口之前以「no stored result excerpt」拒绝，必须人工裁剪或另行取得可信回执。

## 2. OpenAPI 导入器响应白名单开关 `--response-whitelist`

- 默认关闭；仅 `openapi` 模板接受，其他模板退出码 2。
- 关闭时逐操作草稿、聚合草稿与全部生成文件与 DEC-189 后产物字节一致（已用哈希对比验证）。
- 打开后离线推导每个操作的响应白名单（保守 fail-closed 口径）：
  1. 只取操作的 `responses` 中精确三位数字 `2xx` 状态码；出现 `2XX`/`2xx` 通配（即使与精确 2xx 并存）即判不可用、该操作白名单为空（fail-closed）；无精确 2xx 同样为空。
  2. 每个 2xx 响应必须暴露 `application/json`（Swagger 2.0 取响应对象 `schema`）且响应对象与 schema（仅允许内部 `$ref`，最多 8 跳）可解析为带 `properties` 的对象；出现 `allOf`、非对象 schema、非 JSON 媒体类型、缺 schema、外部或未解析 `$ref`、`$ref` 超过 8 跳时，只让该操作白名单为空并告警，不终止整份导入。
  3. 白名单字段 = 各 2xx schema 顶层属性名的交集；仅保留显式标量类型 `string/integer/number/boolean`；排除对象、数组、空类型与 `anyOf/oneOf` 等组合类型；字段名非空且 ≤ 64 字符（按 Unicode 字符/rune 计）；最终字段数 > 64 时整体退回空白名单。
  4. 白名单为空时仍标记该工具启用白名单，并写入确定性告警：响应只返回摘要（`status_code`、`content_type`、`body_sha256`、`body_bytes`、`evidence`），不返回原始响应体。
  5. 运行时（生成的 HTTP 工具）：启用白名单的工具不再返回 `body`/`truncated`，只返回摘要与 `fields`；`fields` 仅含白名单字段中的标量值（string/bool/number），嵌套对象、数组、null 与未列入白名单的字段丢弃；响应整段必须是单个合法 JSON 值（尾随垃圾、非 JSON 或无法解析时 `fields` 为空对象，fail-closed）。
- 打开后写进逐操作草稿 `outputs` 与 `SKILL.md` 边界说明；聚合草稿保持现状不改。
- 代码生成差异仅在打开开关时出现：生成的 `tools.go` 增加白名单元数据字段、`backend.go` 增加过滤逻辑、额外生成 `response_whitelist_test.go` 自检用例；默认路径模板保持原字节。

## 3. 验证

- 执行侧：`core/orchestration/reconcile_excerpt_test.go`（回执载荷形状与 fail-closed 边界；工作流端到端：步骤 1 丢失回执经对账恢复写入摘录、步骤 2 引用成功且审批摘要绑定解析后参数；超大摘录 fail-closed 不派发写步骤；人工 `ResolveUnknown` 不合成摘录）。
- 导入器：`anchor/scaffold/openapi_whitelist_test.go`（白名单推导、`2XX`/`2xx` 通配 fail-closed、`$ref` 8 跳成功/9 跳空白名单、外部与未解析 `$ref` 仅该操作空白名单、字段名 64/65 rune 边界、默认关闭不影响产物、生成后自检含运行时白名单过滤与尾随垃圾用例、开关限定 openapi 模板）；新增测试输入 `anchor/scaffold/testdata/petstore_responses.json`。
- 默认产物哈希：`var/anchor-followup-evidence/` 下改动前后默认与 `--aggregate-by-tag` 全部文件 SHA-256 逐个一致；`--response-whitelist` 产物单独留档。
- 门禁：`GOMAXPROCS=2 go -C <worktree> run ./scripts/check` 与加 `-race` 各一次；`commentlint` 零命中；`go.mod`/`go.sum` 零改动。
