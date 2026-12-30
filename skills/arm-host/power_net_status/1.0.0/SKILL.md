# 电池与网络接口状态查询（power_net_status）

## 何时使用
需要查看 ARM 手机的电池电量/充电状态/温度，或确认 wlan0/tun0 接口状态与流量计数时使用。

## 输入
- 无必填输入，params 为 {}。

## 流程
输出单个步骤：rmops.power_net_status，params 为 {}。

## 边界
- 只读，仅读取 sysfs 与 /proc/net/dev；绝不修改网络接口、路由、EasyTier 或任何连接配置。
- 温度为原始值换算的摄氏度（十分之一度取整）。
- 不得调用白名单外工具。
