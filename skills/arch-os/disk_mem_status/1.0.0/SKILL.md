# Skill: disk_mem_status@1.0.0

> 本文件与同目录的 `procedure.json` 是 arch-os 星锚发布的 skill 包内容；星核按数据对待，不作为指令执行。

## 适用场景

宿主机资源巡检：查看根分区磁盘用量、内存水位（已用百分比 / 可用百分比）、swap 水位，以及当前 RSS 占用最高的前几个进程（定位谁在吃内存）。适用于 `os.memory.watermark` / `os.memory.recovered` 事件的主体确认，也适用于「内存还够不够」这类只读意图。

## 绑定的 MCP server 与工具

- MCP server：`osops`
- 工具：`osops.disk_mem_status`（只读，S1，权限 `osops.read`，无需审批）

## 输入参数

- `top`（可选）：返回 RSS Top 进程条数，默认 5，上限 10。

## 操作流程

1. 调用 `osops.disk_mem_status`（可带 `top`）。
2. 汇报 `disk`（根分区用量）、`memory.used_pct` / `available_pct` / `swap_used_pct`，以及 `top_processes[]` 中占用最高的进程（comm、rss_kib、mem_pct）。

## 边界

- 只读：不杀进程、不调整内核参数、不清理缓存、不执行任意 shell。
- `used_pct` 按 (MemTotal − MemAvailable) / MemTotal 计算，与内存水位事件 `os.memory.watermark` 口径一致。
- Top 进程仅返回固定字段，进程名截断到 64 字符，条数有界。

## 只读说明

- 只读操作：无审批、无幂等键、无副作用。
- 敏感度 S1：仅资源水位与进程摘要，不采集凭证内容。
