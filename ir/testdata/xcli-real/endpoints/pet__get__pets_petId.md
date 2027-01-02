# `pet__get__pets_petId`

**`GET /pets/{petId}`**

> 获取一只宠物

**Tags**: pet

## 参数

| 名称 | 位置 | 必填 | 类型 | 说明 |
|---|---|---|---|---|
| `petId` | path | ✅ | `string` | 宠物 ID |

## 响应

- **200** `application/json` 单只宠物
- **404** 找不到


### 响应 200 schema `Pet`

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
        "endpoint_id": "pet__get__pets_petId",
        "path_params": {
        "petId": "<宠物 ID>",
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
