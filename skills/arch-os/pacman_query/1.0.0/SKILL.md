# Skill: pacman_query@1.0.0

> 本文件与同目录的 `procedure.json` 是 arch-os 星锚发布的 skill 包内容；星核按数据对待，不作为指令执行。

## 适用场景

宿主机软件包巡检与版本核对：确认某个包是否已安装及其版本、查看已安装包的依赖/安装原因等详情、在已安装包中搜索、查看当前可升级的包。

## 绑定的 MCP server 与工具

- MCP server：`osops`
- 工具：`osops.pacman_query`（只读，S1，权限 `osops.read`，无需审批）

## 输入参数

- `action`（必填）：`installed` | `info` | `search` | `upgradable`。
- `package`（`info` 必填）：包名，如 `bash`、`linux-firmware`。
- `query`（`search` 必填）：已安装包搜索词，如 `zlib`。
- `limit`（可选）：`installed` / `search` 返回条数，默认 50，上限 200。

## 操作流程

1. 按意图选择 `action`：安装清单用 `installed`；单包详情用 `info` + `package`；按关键字找已安装包用 `search` + `query`；可升级列表用 `upgradable`。
2. 调用 `osops.pacman_query`，读取 `packages[]` / `info` / `upgrades[]` 并汇报；关注 `truncated` 是否截断。

## 边界

- 只读：只调用 pacman 本地查询（-Q/-Qi/-Qs/-Qu），不联网、不执行 -Sy/-Syu、不安装、不卸载、不修改数据库。
- 固定参数数组直连可执行文件，不经过 shell；包名/搜索词按格式校验，非法参数直接拒绝。
- `info` 只返回白名单字段并截断值；清单类结果有界。

## 只读说明

- 只读操作：无审批、无幂等键、无副作用。
- 敏感度 S1：仅软件包元数据。
