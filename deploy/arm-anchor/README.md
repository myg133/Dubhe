# arm-host：ARM linuxdeploy chroot 非 systemd 轻量星锚

`arm-host` 是部署在手机 linuxdeploy（Android 内核 + Ubuntu 18.04 chroot，非 systemd）上的 OS 锚轻量变种：只用 `/proc`、`/sys`、白名单日志与 `df` 做只读感知，不依赖 systemd / journal / DBus；全部只读技能，影子期运行；**不改动任何网络配置、路由或 EasyTier**。

## 1. 组成

| 组件 | 源/产物 | 说明 |
| --- | --- | --- |
| 内置工具组（单进程） | `cmd/touchpointd`（编译入 `builtin_tools.armops`） | 单进程模板 `touchpoint.builtin.json`：6 个只读工具（全部 READ_ONLY / S1）；旧 `cmd/agentos-mcp-armops`（127.0.0.1:18086/mcp）与 `touchpoint.json` 保留为阶段 1/回滚 legacy 入口 |
| 锚运行时 | `cmd/touchpointd` → `/opt/agentos/bin/touchpointd` | mTLS 连接 `192.168.31.156:7443`（cabin1）；health 127.0.0.1:18085 |
| 轻量能力包 | `armops/`（`fs.go`/`parse.go`/`armops.go` + `mcpserver/`） | 解析 /proc、/sys、df、白名单日志尾部（脱敏）、服务白名单（proc comm + init.d 存在性） |
| 事件源 | `touchpoint/arm_perceiver.go` + 既有 `host-memory-poll` | `arm-mem`（/proc/meminfo 水位，复用既有 host-memory-poll）、`arm-power-net`（电池/网络状态采样与变化）、`arm-cron`（crontab 摘要变化） |
| 技能 | `skills/arm-host/<skill>/1.0.0` | `system_status`、`mem_disk_status`、`proc_status`、`service_status`、`log_query`、`power_net_status`，全部只读 S1 |

### 工具契约

| 工具 | side_effect | 敏感度 | 权限 | 审批 | 幂等 | 数据来源 |
| --- | --- | --- | --- | --- | --- | --- |
| armops.host_status | READ_ONLY | S1 | armops.read | 无 | 是 | /proc/loadavg、/proc/uptime、/proc/cpuinfo、/proc/meminfo、/proc 枚举 |
| armops.mem_disk_status | READ_ONLY | S1 | armops.read | 无 | 是 | /proc/meminfo、df -kP /、/proc 进程 RSS Top |
| armops.proc_list | READ_ONLY | S1 | armops.read | 无 | 是 | /proc/<pid>/{stat,statm}（仅 comm/rss，不含命令行参数） |
| armops.service_status | READ_ONLY | S1 | armops.read | 无 | 是 | 可见 /proc comm + /etc/init.d 脚本存在性 + pid 文件提示（白名单：cron/ssh/rsyslog/easytier-core/xray；hidepid=2 下 root 服务为 pid_file_present_unverified） |
| armops.log_tail | READ_ONLY | S1 | armops.read | 无 | 是 | 白名单日志（syslog/auth/daemon/charge/ddns/aria2）尾部有界读取 + 逐行脱敏 + 拒绝符号链接 |
| armops.power_net_status | READ_ONLY | S1 | armops.read | 无 | 是 | /sys/class/power_supply、/sys/class/net、/proc/net/dev |

## 2. chroot 限制与事件源可得性假设（登录后验证点）

| 能力 | chroot 实测（2026-12-30） | 本锚处理 | 登录后验证点 |
| --- | --- | --- | --- |
| PID 1 / init | PID 1 = Android `/init`；`systemctl status` 输出 `Running in chroot, ignoring request`；无 `/run/systemd/system` | 不使用 systemd；`service_status` 仅按 `/proc` comm 与 `/etc/init.d` 脚本判断 | 重新确认 `systemctl` 无输出/忽略请求 |
| journal | 有 `/bin/journalctl` 但无 systemd-journald；`/var/log/journal` 为空 | 不提供 journal 查询；日志改用白名单文件尾读 | `journalctl -n 1` 应失败/无数据（未启用） |
| rsyslog / syslog 文件 | rsyslogd 未运行；`/var/log/syslog`、`auth.log`、`daemon.log` 均为 0 字节（logrotate 轮转于 18:00） | `log_query` 仍可读这些文件（返回空列表），并支持实际有内容的 `charge`（电池充电日志）、`ddns`、`aria2` | 若后续启动 rsyslog，确认日志开始写入并在 `log_query` 可见 |
| sshd 登录日志 | sshd 在 chroot 内运行（端口 22），但不写 syslog；`/var/log/btmp` 有失败记录增长（148800 B） | 本刀未启用 os-auth-log 事件源（依赖 syslog 或二进制 btmp 解析）；登记为后续可选项 | 检查 `/var/log/auth.log` 是否非空；若为空可确认 btmp/wtmp 方案 |
| cron | `/usr/sbin/cron` 运行中（pid 7792，`/run/crond.pid`、`/run/crond.reboot` 存在）；`crontab` 可用；`/etc/crontab` 644 可读、`/etc/cron.d` 空；root crontab 为 600，非 root 不可读 | `os-cron` 事件源对 `agentos-tp` 可读的 `/etc/crontab` + `/etc/cron.d/*` 计算内容摘要（不落内容），变化即发 `os.cron.changed`；保活入口放 `/etc/cron.d/agentos-arm-anchor`（644，可被摘要感知）；部署时误加的 root crontab 行已从备份恢复移除 | `su -s /bin/sh agentos-tp -c 'cat /etc/cron.d/agentos-arm-anchor'`；`crontab -l -u root | grep -c start-anchor` 应为 0（备份 `/root/crontab-root.pre-arm-anchor`） |
| proc 采样 | `/proc` 以 `hidepid=2` 挂载（`/proc/mounts` 实测）：root 可见约 1450 个进程；非 root 的 `agentos-tp` 仅能看到本 uid 的进程（约 4–7 个），看不到 root 进程；`/proc/meminfo`、`loadavg`、`uptime`、`net/dev`、`/proc/cpuinfo` 仍可读 | `arm-mem`（复用 host-memory-poll，/proc/meminfo，按 MemAvailable 水位）；`proc_list` 返回当前 uid 可见进程；`service_status` 以可见 comm + init.d 脚本存在性 + pid 文件提示判断，root 服务在 hidepid 下为 `state=pid_file_present_unverified` | `su -s /bin/sh agentos-tp -c "ls /proc \| grep -c ^[0-9]"` 应只返回个位数；`cat /proc/mounts \| grep " /proc "` 确认 hidepid=2 |
| 电池/网络 sysfs | `/sys/class/power_supply/{battery,dc,usb}` 可用（battery: Discharging 53%，temp 300 → 30.0°C）；`/sys/class/net/{wlan0,tun0}` 可读；`/proc/net/dev` 可用 | `os-power-net` 事件源采样电池状态/容量/温度、dc/usb 在线、wlan0/tun0 operstate 与流量计数；首次采样发 `os.power.net.sample`，状态变化发 `os.power.net.changed` | 对比 `cat /sys/class/power_supply/battery/capacity` 与工具返回 |
| 内存口径 | MemTotal 5.86 GiB、MemAvailable 4.8 GiB（used_pct≈17.6%）；MemFree 仅 ~70 MB 是 Android 缓存机制正常现象，swap 2.6 GiB 已用 ~7% | 与 arch-host 同口径（MemTotal−MemAvailable）/MemTotal；阈值可按系统方调整；source 名用独立的 `arm-mem` 避免与 arch-host 的 `os-mem` 在 core Welcome.AckedCursors（按 source 名全局键控）冲突导致事件被误裁剪 | 观察 `arm-mem/memory` 事件随阈值切换（部署验收做了 15→75 水位切换） |
| 架构 | 内核 `aarch64`，用户态 `dpkg --print-architecture` = `arm64`，`/bin/ls` ELF aarch64；Ubuntu 18.04.6 LTS | 主产物 `GOOS=linux GOARCH=arm64 CGO_ENABLED=0`；同时交叉编译 `GOARCH=arm GOARM=7` 验证纯 Go 可移植 | 设备上 `uname -m`、`dpkg --print-architecture` 均 arm64/aarch64 |

### 事件源清单（touchpoint.json）

- `arm-mem`：`host-memory-poll`，schema `os.memory`，15s，S1，`warn_pct`/`critical_pct` 可配（模板 75/90；部署验收时临时 15 触发水位事件后恢复 75/90，产生 watermark→recovered 生命周期）。
- `arm-power-net`：`chroot-power-net-poll`，schema `os.power.net`，30s，S1，事件类型 `os.power.net.sample` / `os.power.net.changed`，实体 `power-net`。
- `arm-cron`：`chroot-cron-poll`，schema `os.cron`，60s，S1，事件类型 `os.cron.state` / `os.cron.changed`，实体 `cron`，只发摘要不含内容。

## 3. 部署与无 systemd 保活

### 3.1 专用账号

- 创建系统账号 `agentos-tp`（`useradd -r -d /var/lib/agentos -s /usr/sbin/nologin`），加入 `adm` 组以只读 `/var/log/{syslog,auth.log}`（与 arch-host 将 `agentos-tp` 加入 `systemd-journal` 先例等价）；无 sudo 配置、无管理员权限。
- 状态目录 `/var/lib/agentos` 属主 `agentos-tp`（含 `skills/`、`logs/`、`run/`、`touchpoint.db`、`touchpoint.key`）；配置/证书 `/etc/agentos` 中 `arm-host.key` 0600 属主 `agentos-tp`；二进制 `/opt/agentos/bin` 0644/0755 root 所有；技能 `/etc/agentos/skills` 0644 root 所有。

### 3.2 保活方案：`cron @reboot` vs `setsid nohup`（双方案利弊与取舍）

| 方案 | 优点 | 缺点 | 本锚用法 |
| --- | --- | --- | --- |
| `cron @reboot` | chroot 内 `crond` 实际在运行（pid 7792，`/run/crond.pid`），开机/启动 cron 时自动拉起；无需额外 shell | 只在 cron 启动时触发，不能守护崩溃；`@reboot` 只在 cron 守护启动时执行（cron 已运行后插入不会立即生效） | 作为**开机自启**入口：`/etc/cron.d/agentos-arm-anchor`（0644 root:root）内容 `@reboot root /bin/su -s /bin/sh agentos-tp -c /opt/agentos/bin/start-anchor.sh >/dev/null 2>&1` |
| `setsid nohup` + 双 fork | 立即生效、脱离 SSH 会话与进程组、退出 shell 不杀进程；`start-anchor.sh` 幂等（有 pid 文件且进程活着则跳过） | 无崩溃守护、无开机自启 | 作为**立即启动与幂等拉起**入口，且被 `cron @reboot` 复用 |
| 二选一结论 | 单独 `setsid` 缺开机自启；单独 `@reboot` 缺即时拉起与崩溃守护 | | **组合**：`start-anchor.sh`（setsid nohup 拉 `run-anchor.sh`）+ `run-anchor.sh` 无限循环守护单个 `touchpointd`（每 5s 检查，退出即重启，TERM/INT 优雅停止）+ `/etc/cron.d/agentos-arm-anchor` 的 `@reboot` 调 `start-anchor.sh`。不碰 PM2（避免触碰其已管理的 EasyTier/xray 等应用与 dump 状态）。旧 `agentos-mcp-armops` 二进制/脚本仅备份用于阶段 1/回滚。 |

- 运行身份：`su -s /bin/sh agentos-tp -c '/opt/agentos/bin/start-anchor.sh'`，以 `agentos-tp` 运行，非 root；补充组 `adm`（读白名单日志）与 `3003(aid_inet)`（Android 内核要求创建 socket 的组）；只监听 `127.0.0.1:18085` / `127.0.0.1:18086`，出站仅 TCP 到 `192.168.31.156:7443`。
- 资源约束：`run-anchor.sh` 设置 `GOMAXPROCS=1`、`GOMEMLIMIT=64MiB`（手机常驻进程，压内存峰值）；`AGENTOS_OBSERVABILITY_LOG_FILE=/var/lib/agentos/observability.log.jsonl`。
- 兼容性说明：首次部署 `GOOS=linux GOARCH=arm64` 的 `touchpointd` 在手机上初始化即 `SIGILL`，定位为 wazero v1.8.2 arm64 初始化无条件执行 `MRS ID_AA64ISAR0_EL1`（Android 4.4 内核未开放 EL0 CPUID 寄存器读取）；已将 `github.com/tetratelabs/wazero` 升至 v1.11.0（改用 `golang.org/x/sys/cpu` HWCAP/auxv 探测，`go 1.24.0` 指令），并把依赖 `golang.org/x/sys` 升至 v0.38.0；升级后 `GOOS=linux GOARCH=arm64` 原生二进制在手机正常运行（未使用 `GOOS=android` 动态链接方案）。
- 滚动重启：`kill` 掉某个子进程即可由 supervisor 5 秒内拉起（也是断线重连实测手段）；全停用 `kill $(cat /var/lib/agentos/run/anchor-supervisor.pid)`。
- 回滚：删除 `/etc/cron.d/agentos-arm-anchor`；`kill` supervisor；删 `/var/lib/agentos`、`/etc/agentos`、`/opt/agentos/bin/{agentos-mcp-armops,touchpointd}`；`userdel agentos-tp`；cabin1 侧从 `expected_touchpoints` 与 `cert_monitor` 移除 `arm-host`（并以 `core.json.pre-arm-anchor` 还原）。

### 3.3 mTLS 与注册

- 锚 ed25519 密钥对生成于本机（公钥 pin 写入 cabin1 `expected_touchpoints`；私钥仅上传到 `/var/lib/agentos/touchpoint.key` 0600）。
- `arm-host` 客户端证书由 cabin1 本地 CA 签发（ECDSA P-256，URI SAN `spiffe://agentos.local/touchpoint/arm-host`，OU `kind=touchpoint/owner_dept=it-ops/scope=dept-private`，90 天），放 `/etc/agentos/arm-host.crt|key` 与 `/etc/agentos/ca.crt`；同证书复制到 `var/cabin1/certs/arm-host.crt` 纳入 cert_monitor。
- cabin1 `var/cabin1/core.json`（备份 `core.json.pre-arm-anchor`）追加 `expected_touchpoints` arm-host 条目与 `security.cert_monitor.certs` arm-host 条目；重启 cabin1 生效。

### 3.4 网络零变更红线

- 部署过程**不读写** `/root/Apps/easytier/config.toml`、不调用 `easytier-cli` 变更命令、不重启/停止 `easytier-core`（pid 8469，PM2 管理）、不改任何路由/iptables/DNS/网卡配置；只做只读的 `ps`/`ss`/`sha256sum config.toml`/`ip route`/`ip addr`/`/proc/net/dev` 观测与出站 mTLS 连接。
- 部署前后对照：EasyTier 进程 pid 与启动时长连续（etime 增长）、配置文件 sha256 不变、监听端口不变（0.0.0.0:45943 / 192.168.31.101:39624 / 0.0.0.0:11010）、`tun0` 地址/路由表不变、本机（Windows）经 EasyTier ping 10.10.0.1 与 ssh 往返正常、cabin1 各触点与 bridge 状态正常。

## 4. 影子期

- 仅安装只读技能（全部 S1，READ_ONLY 工具），无任何写工具与 `service_control`；第一刀不放开任何写操作。
- 后续若需受控写（白名单服务 start/stop/restart）需新增独立 S2 工具与 skill、审批与本地限速/急停，按影子期对账达标后逐级放开。

## 5. 单进程迁移样例（K6）

- legacy 模板 `touchpoint.json` 保持 `mcp_server_url` 指向旧 `agentos-mcp-armops`，继续可用；单进程模板见同目录 `touchpoint.builtin.json`：移除 `mcp_server_url`，启用 `builtin_tools.armops`（`read_only:true`，只读组不接受写工具；`allowed_logs`/`allowed_services` 缺省使用内置白名单）。
- 迁移到外部上游或自定义 `mcp_upstreams[]`（含 `headers_ref`）与两阶段切换/回滚见 `deploy/anchor-single-process-migration.md`。
- 升级前只读核对现网 `mcp_timeout_ms` 与各 `timeout_ms`（硬上限 `300000`，超限启动失败 `ERR-CFG-32`）；核对命令见 `deploy/anchor-single-process-migration.md` 第 3 节。
