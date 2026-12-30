# 进程清单查询（proc_status）

## 何时使用
需要查看 ARM linuxdeploy chroot（Android 内核 /proc）中的进程分布、RSS 高占用进程或确认某进程是否在跑时使用。

## 输入
- 可选 limit（默认 50，上限 200）与 sort（ss 默认，或 pid）。

## 流程
输出单个步骤：rmops.proc_list，params 为 {}。

## 边界
- 只读；只返回 pid/ppid/comm/state/rss_kib，不返回命令行参数。
- Android 内核 /proc 以 hidepid=2 挂载，非 root 的 agentos-tp 只能看到本 uid 的进程（含本锚自身进程），看不到 root 进程属正常限制。
- 无法读取的进程会被跳过，不猜测。
- 不得调用白名单外工具。
