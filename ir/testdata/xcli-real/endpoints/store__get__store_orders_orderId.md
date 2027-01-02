# `store__get__store_orders_orderId`

**`GET /store/orders/{orderId}`**

> 查询订单

**Tags**: store

## 参数

| 名称 | 位置 | 必填 | 类型 | 说明 |
|---|---|---|---|---|
| `orderId` | path | ✅ | `string` |  |

## 响应

- **200** `application/json` 订单详情


### 响应 200 schema `Order`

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
        "endpoint_id": "store__get__store_orders_orderId",
        "path_params": {
        "orderId": "<orderId>",
        },
        "query": {},
        "headers": {},
        "body": None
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
