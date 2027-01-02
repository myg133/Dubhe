# `pet__post__pets`

**`POST /pets`**

> 创建一只宠物

**Tags**: pet

## 请求体

- content-type: `application/json` — 一只宠物
- 必填: ✅
- schema: `Pet`

> 一只宠物

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `id` | `string` | — | 唯一 ID |
| `name` | `string` | ✅ | 名字 |
| `tag` | `string` | — | 分类 |

## 响应

- **201** `application/json` 创建成功


### 响应 201 schema `Pet`

> 一只宠物

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `id` | `string` | — | 唯一 ID |
| `name` | `string` | ✅ | 名字 |
| `tag` | `string` | — | 分类 |

## Agent 调用示例

```python
import json, subprocess

req = {
    "jsonrpc": "2.0",
    "id": 1,
    "method": "call",
    "params": {
        "endpoint_id": "pet__post__pets",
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
