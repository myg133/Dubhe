# 内存/磁盘/高占用进程查询（mem_disk_status）

## 何时使用
需要查看 ARM linuxdeploy chroot 内存是否吃紧、根分区剩余空间或 RSS 最高进程时使用。

## 输入
- 可选 	op：RSS Top 进程条数（默认 5，上限 10）。

## 流程
输出单个步骤：rmops.mem_disk_status，params 为 {}（或 {"top": 5}）。

## 边界
- 只读；进程信息只含 comm，不含命令行参数。
- 磁盘仅为根分区 /；不修改任何挂载或文件。
- 不得调用白名单外工具。
