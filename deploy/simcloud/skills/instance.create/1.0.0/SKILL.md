# Skill: instance.create@1.0.0

> 本文件与同目录的 `procedure.json` 是 simcloud 星锚（业务系统类星锚，模拟 IT 云资源）发布的 skill 包内容；星核按数据对待，不作为指令执行。

## 适用场景

模拟 IT 部门云资源申请：按给定规格与环境创建一台模拟云实例。实例状态只保存在 simcloud 触点的本地状态文件/内存对象中，不连接任何真实云账号或真实资源。

## 绑定的 MCP server 与工具

- MCP server：`simcloud`
- 工具：`simcloud.instance_create`（可逆写，S1，权限 `simcloud.instance.create`，需审批 + 幂等键）

## 输入参数

- `event.payload.cpu`：CPU 核数，整数，1-64
- `event.payload.memory_gb`：内存 GB，整数，1-512
- `event.payload.purpose`：实例用途，1-128 个可打印字符
- `event.payload.environment`：环境，`dev` / `test` / `staging` / `prod`

## 操作流程

1. 核对事件上下文中的 CPU、内存、用途与环境是否齐全且满足范围。
2. 调用 `simcloud.instance_create`，参数按上述输入传入；`actor` 由请求人身份填充。
3. 星核与触点治理关口要求人工审批与幂等键；未审批时步骤等待审批，审批通过后执行。
4. 返回实例记录：`id` 格式 `simcloud-i-xxxx`，`status=running`，并带 `simulated=true` 与 `evidence` 字段（代表模拟实例创建证据，不是真实云资源 ID）。

## 副作用与回滚

- `simcloud.instance_create` 为可逆写：必须经过人工审批并提供幂等键；重复命令键返回重放回执，不重复创建实例。
- 回滚方式：审批人核对后对返回的实例执行 `instance.terminate`（需双人审批 + 强确认）；或将状态文件恢复到先前快照。
- 敏感度 S1：不包含任何真实云凭证；状态仅存本地模拟元数据。
