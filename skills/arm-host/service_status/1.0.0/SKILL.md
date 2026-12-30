# 白名单服务状态查询（service_status）

## 何时使用
需要在不依赖 systemd 的 ARM linuxdeploy chroot 内确认 cron、ssh、rsyslog、easytier-core、xray 等白名单服务是否在运行时使用。

## 输入
- 可选 
ame：单个白名单服务名；省略则返回全部白名单服务。

## 流程
输出单个步骤：rmops.service_status，params 为 {}。

## 边界
- 只读，仅按可见 /proc comm、/etc/init.d 脚本存在性与 pid 文件提示判断，不调用 systemctl、不启停服务。
- Android 内核 /proc 以 hidepid=2 挂载，非 root 的 agentos-tp 看不到 root 进程：此时 root 服务 state=pid_file_present_unverified（pid 文件仅为提示，不等同已确认运行），running=false 只表示“未观察到”，不代表一定未运行。
- 严禁触碰 EasyTier 配置或网络设置，仅观察其进程是否在运行。
- 白名单外服务名会被拒绝（unit_not_allowed）。
