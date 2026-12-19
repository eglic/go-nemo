# nss-nemo 函数参考

读者是编写 SQL、迁移查询或补齐函数覆盖的开发者。本文列出当前注册的标量函数、聚合函数与窗口函数；未列出的函数视为不支持。SQL 语法与类型见[SQL 参考](sql.md)，函数注册实现见[functions.go](../engine/functions.go)。

函数名大小写不敏感，调用形态为 `name(args)`。参数不足时多数函数返回 NULL 而不是报错；未知函数返回 `unknown function`。标量函数普遍不遵循 SQL 的 NULL 传播，部分函数会把 NULL 当作 0、空串或字符串 `"NULL"`，使用前应显式 `COALESCE`。

## 聚合与窗口

### 聚合函数

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `count` | `*` 或表达式 | BIGINT | 计数；空输入见边界 |
| `sum` | 数值表达式 | DOUBLE | 忽略 NULL；空输入见边界 |
| `avg` | 数值表达式 | DOUBLE | 忽略 NULL；空输入见边界 |
| `min` | 任意表达式 | 同输入类型 | 忽略 NULL；空输入见边界 |
| `max` | 任意表达式 | 同输入类型 | 忽略 NULL；空输入见边界 |
| `total` | 数值表达式 | DOUBLE | `sum` 的别名式行为；空输入见边界 |

`COUNT(DISTINCT x)` 与 `SUM(DISTINCT x)` 的 `DISTINCT` 当前被解析但不生效。GROUP BY 不强制非聚合列出现在分组键中。

### 窗口函数

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `row_number` | 无 | BIGINT | 分区内行号 |
| `rank` | 无 | BIGINT | 并列排名，跳号 |
| `dense_rank` | 无 | BIGINT | 并列排名，不跳号 |
| `percent_rank` | 无 | DOUBLE | 相对排名 |
| `cume_dist` | 无 | DOUBLE | 累积分布 |
| `ntile` | 正整数 | BIGINT | 分桶编号 |
| `lag` | 表达式[, 偏移] | 同输入类型 | 前 offset 行，默认 1 |
| `lead` | 表达式[, 偏移] | 同输入类型 | 后 offset 行，默认 1 |
| `first_value` | 表达式 | 同输入类型 | 帧内首行 |
| `last_value` | 表达式 | 同输入类型 | 帧内末行 |
| `nth_value` | 表达式, n | 同输入类型 | 帧内第 n 行 |
| 聚合函数 | 同聚合定义 | 同聚合定义 | 在帧内计算 |

窗口支持 `PARTITION BY`、`ORDER BY`、`ROWS` 帧与无偏移的 `RANGE` 帧。`RANGE` 带数值偏移、`GROUPS`、命名窗口与 `FILTER` 不支持。

## 标量函数

### 数值

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `abs` | 数值 | 同类型 | 整数保持整数，浮点保持浮点 |
| `ceil`、`ceiling` | 数值 | DOUBLE | 向上取整 |
| `floor` | 数值 | DOUBLE | 向下取整 |
| `round` | 数值[, 位数] | DOUBLE | 位数默认 0 |
| `trunc` | 数值[, 位数] | DOUBLE | 截断到指定小数位 |
| `sign` | 数值 | BIGINT | 负数、零、正数分别返回 -1、0、1 |
| `sqrt` | 数值 | DOUBLE | 平方根 |
| `power`、`pow` | 底数, 指数 | DOUBLE | 幂 |
| `mod` | 整数, 整数 | BIGINT | 除数为 0 时返回 NULL |
| `greatest` | 任意值列表 | 同类型 | 忽略 NULL |
| `least` | 任意值列表 | 同类型 | 忽略 NULL |
| `random` | 无 | DOUBLE | 区间 [0,1) |

### 空值与类型

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `coalesce`、`ifnull` | 任意值列表 | 首个非 NULL | 全部为 NULL 时返回 NULL |
| `isnull` | 任意值 | BOOLEAN | 是否 NULL |
| `nullif` | 任意, 任意 | 任意 | 相等返回 NULL |
| `typeof` | 任意值 | TEXT | 类型名的小写形式 |

### 字符串与编码

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `length`、`char_length`、`character_length` | 文本 | BIGINT | 按 Unicode 码点数 |
| `octet_length` | 文本 | BIGINT | UTF-8 字节数 |
| `bit_length` | 文本 | BIGINT | 字节数乘 8 |
| `bit_count` | 文本 | BIGINT | 统计字符 `1` 的个数，不是整数的二进制位 |
| `lower`、`upper` | 文本 | TEXT | 大小写转换 |
| `trim`、`ltrim`、`rtrim` | 文本 | TEXT | 去除空白 |
| `lpad`、`rpad` | 文本, 长度[, 填充] | TEXT | 按码点填充或截断 |
| `substring`、`substr` | 文本, 起始[, 长度] | TEXT | 起始为 1 |
| `replace` | 文本, 原串, 新串 | TEXT | 全部替换 |
| `reverse` | 文本 | TEXT | 按码点反转 |
| `repeat` | 文本, 次数 | TEXT | 重复 |
| `position` | 子串, 文本 | BIGINT | 返回 1 基位置，未找到为 0 |
| `split_part` | 文本, 分隔符, 序号 | TEXT | 序号从 1 开始 |
| `concat` | 任意值列表 | TEXT | 逐值拼接 |
| `concat_ws` | 分隔符, 值列表 | TEXT | 用分隔符拼接 |
| `starts_with`、`ends_with`、`contains` | 文本, 文本 | BOOLEAN | 前缀、后缀、包含 |
| `hex_encode` | 文本 | TEXT | UTF-8 字节转 hex |
| `hex_decode` | 文本 | TEXT | hex 转文本，失败报错 |
| `base64_encode`、`base64_decode` | 文本 | TEXT | Base64 编解码 |
| `string_split` | 文本, 分隔符 | ARRAY | 按分隔符切分；结果超过 128 个元素报错 |
| `bit_and`、`bit_or`、`bit_xor` | 整数, 整数 | BIGINT | 按位运算 |
| `bit_not` | 整数 | BIGINT | 按位取反 |

### 数组

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `array_append`、`array_prepend` | 数组, 值 | ARRAY | 尾部或头部追加 |
| `array_concat` | 数组, 数组 | ARRAY | 拼接 |
| `array_contains` | 数组, 值 | BOOLEAN | 是否包含 |
| `array_get` | 数组, 序号 | 任意 | 1 基索引，越界返回 NULL |
| `array_length` | 数组 | BIGINT | 元素数 |
| `array_empty` | 数组 | BOOLEAN | 是否为空 |
| `array_first`、`array_last` | 数组 | 任意 | 首尾元素 |
| `array_sum`、`array_avg` | 数组 | DOUBLE | 数值求和、均值 |
| `array_min`、`array_max` | 数组 | 任意 | 最小、最大元素 |
| `array_unique` | 数组 | ARRAY | 按字符串键去重（保序） |
| `array_sort` | 数组 | ARRAY | 按比较器排序 |
| `array_reverse` | 数组 | ARRAY | 反转 |
| `array_slice` | 数组, 起始, 结束 | ARRAY | 1 基、闭区间 |
| `array_lower`、`array_upper` | 数组 | BIGINT | 固定返回 1 与元素数 |
| `array_join` | 数组[, 分隔符] | TEXT | 元素拼接，分隔符缺省 `,` |
| `array_to_json` | 数组 | TEXT | JSON 文本 |

标量值传给数组函数时按单元素数组处理；文本形式的 `[ ... ]` 会尝试按 JSON 数组解析。

数组字面量用 `[1,2,3]` 写法，元素类型自动推断（整数→BIGINT、混合数值→DOUBLE、字符串→TEXT），不做 PostgreSQL 的强类型标注；数组是扁平的，不支持嵌套数组。元素上限 128，声明列用 `ARRAY(SUBTYPE, LEN)`；`array_cardinality`/`array_dims`/`array_ndims` 已移除，`array_is_empty` 改名 `array_empty`，`array_to_string` 改名 `array_join`，`string_to_array` 改名 `string_split`。

### 字典

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `dict_size` | 字典 | BIGINT | 键数量 |
| `dict_is_empty` | 字典 | BOOLEAN | 是否为空 |
| `dict_has_key` | 字典, 文本 | BOOLEAN | 是否含键 |
| `dict_get` | 字典, 文本 | 任意 | 缺失返回 NULL |
| `dict_get_or` | 字典, 文本, 默认值 | 任意 | 缺失返回默认值 |
| `dict_set` | 字典, 文本, 值 | 字典 | 返回新字典 |
| `dict_remove` | 字典, 文本 | 字典 | 返回新字典 |
| `dict_keys`、`dict_values` | 字典 | ARRAY | 按 key 排序 |
| `dict_merge` | 字典, 字典 | 字典 | 后者覆盖前者 |
| `dict_to_json` | 字典 | TEXT | JSON 文本 |

### JSON 对象/数组修改与口令

JSON 值在 SQL 里是**二进制 JSONB**（不是文本）：函数返回 JSONB，只有结果渲染或显式
`CAST(... AS TEXT)` 时才序列化。因此 `json_object_set(...)` 不能直接写进 `VARCHAR`
或标量列（报 `cannot store JSONB in ...`），需要 `CAST(... AS TEXT)` 或存进 JSON 集合。

| 函数 | 说明 |
| --- | --- |
| `json_new_object()` | 空 JSON 对象（JSONB） |
| `json_object_set(json,key,value)` | 设置对象字段，返回 JSONB |
| `json_object_unset(json,key)` | 删除对象字段，返回 JSONB |
| `json_new_array()` | 空 JSON 数组（JSONB） |
| `json_array_push(json,value)` | 追加元素，返回 JSONB |
| `json_array_pop(json)` | 删除末元素，返回 JSONB |
| `json_array_shift(json)` | 删除首元素，返回 JSONB |
| `nss_cipher_generate([len])` | 默认 12 位随机大小写字母/数字，4..64 |
| `nss_cipher_evaluate(str)` | 估算猜测熵 E（bit，两位小数） |
| `MD5(text)` / `SHA1(text)` | 十六进制哈希 |
| `PASSWD(text)` | 使用 `@@password_salt` 的带盐 SHA-256 摘要 |

### JSONB

只有一种 JSON 值类型 JSONB（二进制文档节点），`JSON` 关键字只是它的别名，不存在"传统文本 JSON"类型。普通表不能使用 JSON/JSONB 列；JSON 文档请使用 JSON TABLE。以下函数可用于表达式和 JSON TABLE 的 `$` 文档；参数接受 JSONB 值、JSON 文本或 ARRAY/DICT。

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `json_to_dict`、`json_to_array` | JSONB/文本 | DICT、ARRAY | JSON 解析为复合值 |
| `array_to_json`、`dict_to_json` | ARRAY/DICT | JSONB | 复合值转 JSONB |
| `json_valid` | JSONB/文本 | BOOLEAN | 是否为合法 JSON |
| `json_length` | JSONB/文本 | BIGINT | 数组/对象元素数，标量为 0 |
| `json_keys`、`json_values` | JSONB/文本 | ARRAY | 对象键/值，按文档内顺序 |
| `json_extract`、`json_value` | JSONB/文本, 路径 | 任意 | 路径取值；标量返回类型值，复合返回 JSONB |
| `json_get_text`、`json_get_int`、`json_get_float`、`json_get_bool` | JSONB/文本, 路径 | 指定类型 | 类型化取值 |
| `json_typeof` | JSONB/文本 | TEXT | null、boolean、number、string、array、object |
| `json_pretty` | JSONB/文本 | TEXT | 缩进格式化 |
| `json_contains` | JSONB/文本, 文本 | BOOLEAN | 序列化结果子串匹配，语义较弱 |
| `json_exists` | JSONB/文本, 路径 | BOOLEAN | 路径是否存在 |
| `json_insert`、`json_set` | JSONB/文本, 路径, 值 | JSONB | 写入或覆盖；值参数保留原类型，文本按 JSON 字符串 |
| `json_remove` | JSONB/文本, 路径 | JSONB | 删除路径 |
| `jsonb_extract`、`jsonb_contains`、`jsonb_set` | 同 JSON 版本 | 同 JSON 版本 | JSONB 别名 |

路径写法：`$.a.b`、`$[0]`、`$.items[1].sku`（前导 `$` 可省略）；字段缺失或下标越界返回 NULL。

### 时间

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `current_date` | 无 | DATE | 当前数据库浮动时区日期的 epoch 天数 |
| `current_time` | 无 | TIME | 当前数据库浮动时区当日微秒数 |
| `current_timestamp`、`now` | 无 | TIMESTAMP | 当前绝对时刻（微秒时间戳） |
| `date_part`、`extract` | 字段, 时间值 | BIGINT 或 DOUBLE | 取 year、month、day、hour、minute、second、epoch、dow、doy |

`date_part` 对 DATE、TIME、TIMESTAMP 与 ISO 文本按类型解释；TIMESTAMP 的字段按数据库全局浮动时区（`@@timezone`，缺省 `CST`）展示。未知字段返回 0。`dow` 以 0 表示周日，`doy` 为一年中的第几天。

### OOID

OOID 以 `BIGINT` 原始值保存；字段布局为 `cat | min | uid | seq | crc`。

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `ooid_valid` | OOID 原始值 | BOOLEAN | 检查保留位、分类和 CRC4 |
| `ooid_stringfy` | OOID 原始值 | TEXT | 转换为紧凑字符串形式 |
| `ooid_match_cat` | OOID 原始值, 分类字母 | BOOLEAN | 匹配 `A`..`Z` 分类 |
| `ooid_match_uid` | OOID 原始值, uid | BOOLEAN | 匹配 12 位 uid（0..4095） |
| `ooid_time_before` | OOID 原始值, 时间文本 | BOOLEAN | OOID 分钟早于阈值；输入缺秒时按 `:00` 比较 |
| `ooid_time_after` | OOID 原始值, 时间文本 | BOOLEAN | OOID 分钟晚于阈值；输入缺秒时按 `:59` 比较 |

时间阈值按数据库全局浮动时区解析；带显式偏移的文本按其偏移解析。

### UUID、网络与范围

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `uuid_generate` | 无 | UUID | 随机 16 字节 |
| `uuid_parse` | 文本 | UUID | 去连字符后按 hex 解析 |
| `uuid_to_string` | UUID | TEXT | 标准带连字符形式 |
| `is_ipv4`、`is_ipv6` | 文本 | BOOLEAN | 基于点号/冒号的启发式判断 |
| `host` | 文本 | TEXT | 去掉 `/` 后缀 |
| `netmask` | 文本 | TEXT | 取 `/` 后缀；无后缀返回 24 |
| `range` | 下界, 上界 | RANGE | 生成 `[lo, hi)` 文本 |
| `range_lower`、`range_upper` | RANGE | TEXT | 取边界 |
| `range_contains` | RANGE, 数值 | BOOLEAN | 数值是否落在区间 |

网络函数是便捷实现，不做完整地址合法性校验。

### 序列

| 函数 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `nextval` | 序列名 | BIGINT | 取下一个值；序列不存在时自动创建 |
| `currval` | 序列名 | BIGINT | 当前值；不存在报错 |
| `nextval_range` | 序列名, 数量 | ARRAY | 返回 `[start, end]` 两元素数组 |

序列函数会修改数据库状态，与普通标量函数不同；在事务中调用时，序列推进不随事务回滚。

## 已知边界

- 标量函数普遍不传播 NULL；`length(NULL)`、`lower(NULL)` 等会按字符串 `"NULL"` 计算，数值函数可能按 0 计算。
- 聚合空输入行为未对齐标准 SQL：`COUNT(*)` 返回 1，带列聚合报 `unknown column`。
- `DISTINCT` 聚合参数未生效。
- `json_contains` 是序列化文本的子串匹配，不是结构化包含。
- `bit_count` 统计字符 `1`，不是整数的二进制位。
- `array_unique`、`json_contains` 等基于字符串表示，复合值和类型差异可能产生非预期结果。
- 时间列的文本转换与 ISO 字面量支持不完整；`date_part` 使用数据库全局浮动时区。
- 函数参数数量通常不做严格校验，缺参可能返回 NULL。

## 变更日志

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-07 | 1.0 | 新增函数参考：聚合、窗口、标量与边界说明 |

## 宿主注入的 Go 函数

嵌入方可把 Go 回调注入为 SQL 函数，不需要 SQL DDL：

```go
db, err := engine.OpenWithOptions(dir, engine.OpenOptions{
    HostFunctions: []engine.HostFunctionSpec{{
        Name:    "host_add",
        MinArgs: 2,
        MaxArgs: 2,
        Fn: func(ctx context.Context, db *engine.DB, args []engine.Value) (engine.Value, error) {
            return engine.IntValue(args[0].I + args[1].I), nil
        },
    }},
})
```

```sql
SELECT host_add(2, 3);
```

也可以打开后注册：

```go
err := db.RegisterHostFunction(engine.HostFunctionSpec{...})
```

规则：

- 名称大小写不敏感，宿主函数优先于内置函数；
- 默认不允许覆盖内置函数，需要 `Override: true`；
- 不是持久化对象：master.ms 不保存 Go 代码，每次进程启动必须重新注入；
- 回调 panic 会被捕获并转成 SQL 错误；
- 回调可通过 `db` 再次查询，但要自行避免锁/递归问题；
- `ctx` 来自当前 SELECT；非 SELECT 路径没有上下文时使用 `context.Background()`；
- 参数/返回值使用 `engine.Value`，返回值会做 ARRAY 长度检查。

`CREATE FUNCTION ... AS '...'` 目前只登记 master 元数据，不参与执行；Go 注入是独立的进程内机制。
