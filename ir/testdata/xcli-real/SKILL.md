---
name: pet-store-api
description: 调 Pet Store API 后端 HTTP 接口（OpenAPI 1.0.0，5 个接口）。极简示例 API，用于测试 x-cli 的端到端流程。 包含 2 个业务域：pet 和 store。。主要业务：pet、store。 已配 2 个多步工作流。当用户要查 / 改 / 创建 / 删除 Pet Store API 的数据时加载此 skill。
---

# Pet Store API — x-cli skill


> 本 skill 支持 `auth.yaml` session bootstrap —— 如需登录后端，复制同目录下 `auth.example.yaml` 为 `auth.yaml` 填上 creds。scope 详见 meta-skill 的 `scope.md`。
> 自动生成自 OpenAPI 1.0.0，由 x-cli 渲染。请勿手动修改。

极简示例 API，用于测试 x-cli 的端到端流程。
包含 2 个业务域：pet 和 store。


**Base URL**: `https://petstore.example.com/v1`

## 调用约定

skill 通过 JSON-RPC 2.0 over stdio 调 x-cli：

```text
x serve          # 启动 x-cli 的 stdio JSON-RPC 服务
                 # skill 端按行写 JSON 请求，按行读 JSON 响应
```

请求示例：

```json
{"jsonrpc":"2.0","id":1,"method":"call","params":{"endpoint_id":"<id>","path_params":{},"query":{},"headers":{},"body":{}}}
```

## 业务域

### `pet`（3 个接口）

- [`pet__get__pets`](./endpoints/pet__get__pets.md) — `GET /pets` — 列出宠物
- [`pet__post__pets`](./endpoints/pet__post__pets.md) — `POST /pets` — 创建一只宠物
- [`pet__get__pets_petId`](./endpoints/pet__get__pets_petId.md) — `GET /pets/{petId}` — 获取一只宠物

### `store`（2 个接口）

- [`store__post__store_orders`](./endpoints/store__post__store_orders.md) — `POST /store/orders` — 下单
- [`store__get__store_orders_orderId`](./endpoints/store__get__store_orders_orderId.md) — `GET /store/orders/{orderId}` — 查询订单

## 工作流

工作流把多个接口串成多步任务，agent 按步骤顺序调用。

- [`买宠物并查询订单`](./workflows/%E4%B9%B0%E5%AE%A0%E7%89%A9%E5%B9%B6%E6%9F%A5%E8%AF%A2%E8%AE%A2%E5%8D%95.md) — 2 步
- [`平行获取宠物和订单`](./workflows/%E5%B9%B3%E8%A1%8C%E8%8E%B7%E5%8F%96%E5%AE%A0%E7%89%A9%E5%92%8C%E8%AE%A2%E5%8D%95.md) — 3 步

