# `store__post__store_orders`

**`POST /store/orders`**

> 下单

**Tags**: store

## 请求体

- content-type: `application/json` — 一个订单
- 必填: ✅
- schema: `Order`

> 一个订单

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `id` | `string` | — |  |
| `petId` | `string` | ✅ |  |
| `quantity` | `integer` | ✅ |  |
| `status` | `string` | — | 订单状态 |

## 响应

- **201** `application/json` 下单成功


### 响应 201 schema `Order`

> 一个订单

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `id` | `string` | — |  |
| `petId` | `string` | ✅ |  |
| `quantity` | `integer` | ✅ |  |
| `status` | `string` | — | 订单状态 |

## Agent 调用示例

```python
import json, subprocess

req = {
    "jsonrpc": "2.0",
    "id": 1,
    "method": "call",
    "params": {
        "endpoint_id": "store__post__store_orders",
        "path_params": {},
        "query": {},
        "headers": {},
        "body": {}
    },
}

proc = subprocess.run(
    ["x", "serve"],
    input=json.dumps(req),
    capture_output=True,
    text=True,
)
resp = json.loads(proc.stdout.strip())
```
