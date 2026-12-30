# ARM chroot 主机状态查询（system_status）

## 何时使用
需要了解 ARM linuxdeploy chroot 主机整体运行状态（负载、运行时长、CPU 数、进程数、内存水位）时使用；不依赖 systemd 或 journal。

## 输入
- 无必填输入，params 为空对象 {}。

## 流程
输出单个步骤：rmops.host_status，params 为 {}。

## 边界
- 只读，不修改任何系统状态，不触碰网络配置或 EasyTier。
- 只能调用本技能绑定的只读工具；不得调用白名单外工具。
- 返回的负载与内存仅供参考，非 systemd 环境不推断服务健康。
