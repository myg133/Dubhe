# Temporal 生产部署清单（DEC-05）

本清单把 Temporal 作为自建私有持久执行引擎部署：PostgreSQL 持久化、独立 namespace `agent-os-prod`、task queue `agent-os-core`。**mTLS 未启用（显式关闭）**：`docker-compose.yml` 不挂载 TLS 证书或模板，星核 `orchestration` 的 `client.Dial` 也未配置 TLS；`config/server-tls.example.yaml` 仅作为后续端到端接入（Temporal 服务端 TLS 环境变量/挂载 + 星核客户端 TLS 配置）的参考模板，当前不生效。

## 文件

- `deployment.json`：namespace、task queue、端口、动态配置与 PostgreSQL/mTLS 逻辑配置（`mtls.enabled=false`，显式未启用）。
- `docker-compose.yml`：PostgreSQL 16 + Temporal Server（auto-setup 1.24.2，`DEFAULT_NAMESPACE=agent-os-prod`）+ Admin Tools（创建并确认 namespace）+ Temporal UI。
- `config/dynamicconfig.yaml`：开启 Worker Deployment Versioning（`system.enableDeploymentVersions=true`）。
- `config/server-tls.example.yaml`：Temporal 服务端 gRPC mTLS 参考模板（当前未挂载、未启用）。
- `certs/`：仅在未来启用 mTLS 时使用（当前未挂载）；届时由本地 CA/运维签发后只读挂载：`ca.pem`、`server.pem`、`server.key`、`client-ca.pem`；私钥不入库、不进镜像。

## 生产部署步骤

1. 注入 `TEMPORAL_POSTGRES_PASSWORD`（只在部署环境变量/密钥文件，不写配置）。
2. 启动 `docker compose -f deploy/temporal/docker-compose.yml up -d`；auto-setup 以 `DEFAULT_NAMESPACE=agent-os-prod` 创建 namespace，`temporal-admin-tools` 会幂等执行 `namespace create` 并在成功/已存在后 `namespace describe` 退出 0。
3. 星核配置：`temporal.address` 指向 Temporal frontend、`temporal.namespace="agent-os-prod"`、`temporal.task_queue="agent-os-core"`、`temporal.deployment_name="agent-os-core"`、`temporal.worker_version=<build-id>`（启用 Worker Deployment Versioning；释放前先部署新版本 worker，再将 workflow 路由到新版本）。当前清单 frontend 为明文 gRPC（7233），仅应部署在内网并由网络策略限制访问；如需 mTLS，必须同时接线 Temporal 服务端 TLS 与星核客户端 TLS，当前未实现（`deployment.json` 已标注 `mtls.enabled=false`）。
4. Worker 版本兼容：工作流代码中新增行为必须使用 `workflow.GetVersion`；当前 `TaskWorkflow` 中的 `task-workflow-versioned-v1` 只是占位 marker（丢弃返回值、不改变执行分支），不是已验证的兼容逻辑。真实 v1→v2 回放兼容测试验证的是合成工作流 `MS10CompatWorkflow`/`ms10-compat-v2`（`tests/ms10_temporal_test.go`）；TaskWorkflow 自身的 v1→v2 兼容未演练（残余）。在途 TaskRun 固定版本（Pinned）等待审批/对账，升级不改变其确定性。
5. 备份：Temporal 持久化库随 PostgreSQL 备份恢复；namespace 配置与 task queue 为无状态，重启用同一 PostgreSQL 恢复即可；星核存储备份见 `agentos-backup`。

## 校验与未实跑说明

- 静态校验：`docker compose -f deploy/temporal/docker-compose.yml config --quiet`（需提供 `TEMPORAL_POSTGRES_PASSWORD` 占位值，非真实密钥）；本仓库当前交付环境 Docker daemon 不可用，仅完成该静态校验，**未实跑** `compose up`、`namespace describe` 或按清单 task queue 跑任务；具备 Docker 的环境需按上述步骤实测并核对 `temporal operator namespace describe --namespace agent-os-prod` 与 `agent-os-core` 任务执行。
- `deployment.json` 的 `mtls.enabled=false` 与本文件及 compose 一致；启用 mTLS 需同时修改 Temporal 服务端 TLS 配置/挂载与星核 `client.Dial` TLS 配置，当前未实现。

## 本地/测试启动（按部署清单）

```bash
go run ./scripts/temporal-prod -smoke -port <free-port> -ui-port <free-ui-port> -http-port <free-http-port> -metrics-port <free-metrics-port>
```

`-smoke` 使用固定版本 CLI 1.11.0 启动 dev server（namespace `agent-os-prod`，SQLite 持久化文件隔离在 `var/temporal-prod-*`），等待前端端口就绪并执行 `temporal operator namespace describe --namespace agent-os-prod` 后退出 0。不带 `-smoke` 时保持前台运行，直到收到终止信号；`-db-file` 可指定持久化文件路径用于重启演练。
