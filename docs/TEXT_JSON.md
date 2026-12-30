# 字符串和 JSON

运行 `go run ./examples/json`。[Go 主程序](../examples/json/main.go)将最多 16 KiB 的消息交给池中的 VM。[PHP 规则](../examples/json/preview.php)按 UTF-8 码点截取前 12 个字符，将超出整数范围的编号保留为字符串，用 `JsonSerializable` 选择输出字段。

```json
{"id":"9223372036854775808","length":17,"preview":"您的订单已发货📦，点击查","truncated":true}
```

第二条输入故意缺少值，Go 收到 `JsonException`，示例输出 `JSON error 4`。输入始终作为数据传入。宿主无需安装 PHP、mbstring 或其他运行库。

## 字符串

[函数签名与示例](BUILTINS.md) · [单项运行](../examples/builtins/) · [内置函数对照](TESTING.md#builtin-checks)

用 `function_exists('mb_strlen')` 或 `function_exists('json_validate')` 查询当前 VM 的可用函数。查询包含 Go 绑定，按字面名称查找，不补当前命名空间。一个函数可用不代表整个扩展已实现。

| PHP 函数 | 返回值与边界 |
| --- | --- |
| `strlen($string)` | 字节数，包含 `\0` |
| `mb_strlen($string, $encoding = null)` | 默认按 UTF-8 码点计数。`mb_strlen("e\u{301}")` 为 2，`strlen` 为 3 |
| `substr($string, $offset, $length = null)` | 按字节截取，允许从多字节字符中间切开 |
| `mb_substr($string, $start, $length = null, $encoding = null)` | 按下表中的编码和字符位置截取 |
| `strpos($haystack, $needle, $offset = 0)` | 返回首次匹配的字节偏移，未找到返回 `false`。位置 0 和未找到必须用 `===` 区分。起始偏移超界抛 `ValueError` |
| `str_contains`、`str_starts_with`、`str_ends_with` | 两个参数 `$haystack`、`$needle`。按字节区分大小写。空查找串返回 `true` |
| `strtoupper($string)`、`strtolower($string)` | 仅转换 ASCII 字母，其他字节原样保留 |
| `mb_strpos($haystack, $needle, $offset = 0, $encoding = null)` | 以字符为单位返回位置，负偏移从尾部算，越界抛 `ValueError`。未命中返回 `false` |
| `mb_strtolower`、`mb_strtoupper` | 支持全字符大小写映射，如 `Straße` 转大写得到 `STRASSE`，`ΟΣ` 转小写得到 `ος`。输出长度可能改变 |
| `trim`、`ltrim`、`rtrim` | 按字节匹配字符清单，支持 `a..z`，不按 Unicode 空白分类 |
| `explode`、`implode` | 分隔符为空时 `explode` 抛 `ValueError`。正数限制分段数量，0 按 1 处理，负数舍弃末尾若干段。`implode` 接受单个数组或分隔符后接数组 |
| `str_replace` | 可依次替换多个查找串，数组主题保留键。第四个参数需为可写位置，记录总替换次数 |
| `sprintf`、`number_format` | 字节宽度和精度、参数选择及限制见[兼容表](COMPATIBILITY.md#builtins)。`number_format` 支持负小数位和自定义分隔符 |

截取时负起点从末尾算，负长度表示去掉末尾的相应长度。省略长度或显式传 `null` 取到末尾。超出范围的起点会截到边界。UTF-8 使用 mbstring 的无效序列分组规则，例如 `"\xe1\x80A"` 计作两个字符，截取全部得到 `"?A"`。不按字形簇计数，不做 Unicode 规范化。

| 函数 | 接受的编码 |
| --- | --- |
| `mb_strlen`、`mb_substr`、`mb_strpos`、`mb_strtolower`、`mb_strtoupper` | UTF-8、8bit、ASCII、ISO-8859-1、Windows-1252、UTF-16、UTF-32、UCS-2、UCS-4，含后四项的 BE 和 LE 变体 |
| 仅 `mb_strlen` | GBK、GB18030、GB18030-2022、GB2312、BIG5、SJIS（含 Shift_JIS）、SJIS-win、CP932 |

编码名不区分 ASCII 大小写。常用别名包括 `UTF8`、`binary`、`latin1` 和 `CP936`，完整列表见[编码表](../mbstring.go)。`null` 始终选 UTF-8。未实现进程级配置、编码检测、跨编码转换和其他 mbstring 接口。编码名不受支持、超过 64 字节或含 NUL 时抛 `ValueError`。部分版本的 PHP 会把编码名截断到 NUL，本项目明确拒绝。不要用长度函数验证输入编码。

**异常输入**　`mb_strpos` 按前导字节宽度前进，从末尾倒数时跳过续字节，结果按匹配前的非续字节数计算。损坏的 UTF-8 上，搜索位置可能与 `mb_strlen` 的长度口径不同。[PHP 8.5.4 的搜索实现](https://github.com/php/php-src/blob/php-8.5.4/ext/mbstring/mbstring.c#L1749-L1817)

[原生对照](../builtin_mb_vectors_test.go)覆盖 1,392 组编码输入，每组测试 6 个偏移和两种大小写变换。其中 265 组含损坏的 UTF-8。若正向偏移按前导字节宽度前进后会越过缓冲区，VM 直接抛 `ValueError`，不依赖原生库对这类输入的处理。截断序列边界由 [Go 测试](../mbsearch_test.go)单独检查。需要按位置切分字段时，建议先用 Go 的 `utf8.ValidString` 校验输入和搜索串。Unicode 版本及少见的组合字符上下文也可能影响大小写映射。

下列边界与本机 PHP 8.5.4 对照过，见[原生测例](../scripts/mb_reference_test.go)。

- `mb_substr` 的 `$start` 或 `$length` 为 `PHP_INT_MIN` 时抛 `ValueError`。按字节截取的 `substr` 仍按字符串边界截断。
- `UTF-16` 识别并去掉开头的字节序标记，缺省按大端读，截取结果按大端写。显式 `UTF-16BE` 和 `UTF-16LE` 保留字节序，开头的标记按普通字符计数。配对的代理项算一个字符，孤立代理项和残缺的单字节各替换为一个 `?`。
- `UCS-2` 按 2 字节、`UCS-4` 和 `UTF-32` 按 4 字节分组。计数和负索引用完整单元数，正向截取到末尾时可以包含残留字节。例如 `mb_strlen("1234567", "UCS-2")` 为 3，`mb_substr("1234567", -1, null, "UCS-2")` 返回 `"567"`。

## JSON

| PHP 函数 | 成功 | 默认失败 |
| --- | --- | --- |
| `json_encode($value, $flags = 0, $depth = 512)` | JSON 字符串 | `false` |
| `json_decode($json, $associative = null, $depth = 512, $flags = 0)` | 对象、数组或标量 | `null`。合法 JSON `null` 也返回 `null` |
| `json_validate($json, $depth = 512, $flags = 0)` | `true` | `false`。只检查语法，不构建结果树 |
| `json_last_error()`、`json_last_error_msg()` | 当前 VM 会话最近记录的错误码、消息 | 无错误时为 `0` 和 `"No error"` |

```php
<?php
try {
    $order = json_decode($input, true, 32, JSON_THROW_ON_ERROR | JSON_BIGINT_AS_STRING);
    return json_encode($order, JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR);
} catch (JsonException $e) {
    return $e->getCode();
}
```

**对象与顺序**

- 解码为 `stdClass` 时保留属性名和输入顺序。重复名取最后一个值，位置不变。以 NUL 起始的属性名会使对象解码失败，语法校验和关联数组解码可以成功。
- 如果输入里同时有多个错误，解码和校验可能报告不同的错误。例如 `{"\u0000key":1e+}` 解码为对象时，PHP 先读到完整的数字 `1`，再检查属性名，报 `JSON_ERROR_INVALID_PROPERTY_NAME`（9）。关联数组允许这个键，和 `json_validate` 一样报 `JSON_ERROR_SYNTAX`（4）。
- `$associative = true` 将对象转换为有序 PHP 数组，使用 [PHP 数字字符串键规则](ARRAYS.md#keys)。显式 `false` 选择对象。仅在参数省略或为 `null` 时读取 `JSON_OBJECT_AS_ARRAY`。JSON 列表始终解码为 PHP 数组。
- 编码按插入顺序输出。键严格按 `0..n-1` 排列时输出列表，空数组为 `[]`。其他数组输出对象。`json_decode('{"0":"x","1":"y"}', true)` 再编码会变成 `["x","y"]`，空对象也会变成 `[]`。需要保持对象形状时用默认对象模式。
- 普通对象只输出已初始化的公开实例属性。实现 [`JsonSerializable`](https://www.php.net/manual/en/class.jsonserializable.php) 时调用公开的 `jsonSerialize()`，返回自身则取公开属性。调用方在父类中定义的同名私有方法不会替代这个公开方法。带值枚举默认输出关联值，无关联值枚举默认报错。循环引用会报错，重复使用同一个非递归对象是合法的。`jsonSerialize()` 内再次调用 `json_encode` 时也检查正在序列化的对象，回调抛出异常后可再次尝试。[重入测试](../json_test.go)
- 编码期间尽量不要修改正在遍历的对象。嵌套的 `jsonSerialize()` 可能调用 PHP 或 Go。数组按写时复制规则保护原顺序，动态属性使用浅快照，已声明的属性取遍历到该槽时的值，显式引用仍可观察到变化。[回调修改父容器的对照测试](../scripts/json_reference_test.go)
- 整数使用 `int64`。超范围的整数字面量默认转为 `float64`，可能丢精度。`JSON_BIGINT_AS_STRING` 可保留这类整数的十进制文本，不影响小数和带指数的数。编码浮点按 PHP 默认 `serialize_precision=-1` 的格式处理。不要对编号、手机号或带前导零的字段使用 `JSON_NUMERIC_CHECK`。
- `JSON_NUMERIC_CHECK` 遵循 PHP 8.5 的数字字符串转换。例如 `"00123"` 编为 `123`，`"-9223372036854775808"` 编为整数，最后再加一个空格则编为 `-9.223372036854776e+18`。对极长十进制输入，先把显式指数的绝对值限制在 19,999，再结合小数点位置舍入。[边界测试](../decimal_test.go)覆盖负零、极小值和相邻浮点数的中点。

**选项与错误**

| 用途 | 可组合常量 |
| --- | --- |
| 编码结构和数值 | `JSON_FORCE_OBJECT`、`JSON_NUMERIC_CHECK`、`JSON_PRETTY_PRINT`、`JSON_PRESERVE_ZERO_FRACTION` |
| 编码转义 | `JSON_HEX_TAG`、`JSON_HEX_AMP`、`JSON_HEX_APOS`、`JSON_HEX_QUOT`、`JSON_UNESCAPED_SLASHES`、`JSON_UNESCAPED_UNICODE`、`JSON_UNESCAPED_LINE_TERMINATORS` |
| 部分编码 | `JSON_PARTIAL_OUTPUT_ON_ERROR`。优先于 `JSON_THROW_ON_ERROR`，返回部分结果并记录错误码 |
| 解码 | `JSON_OBJECT_AS_ARRAY`、`JSON_BIGINT_AS_STRING` |
| 编码和解码 | `JSON_THROW_ON_ERROR`、`JSON_INVALID_UTF8_IGNORE`、`JSON_INVALID_UTF8_SUBSTITUTE` |
| 语法校验 | 仅允许 `0` 或 `JSON_INVALID_UTF8_IGNORE`，其他标志抛 `ValueError` |

普通模式下读取 `json_last_error()` 要紧跟目标调用，后续 JSON 操作可能覆盖状态。`JSON_THROW_ON_ERROR` 下成功和失败都不覆盖原来的记录，JSON 处理失败会抛 `JsonException`，其 `getCode()` 对应 `JSON_ERROR_*`。嵌套的普通 JSON 调用仍可改写状态。`jsonSerialize()` 抛出的异常原样传播。[常量与消息](../json.go)包含 `JSON_ERROR_NONE` 至 `JSON_ERROR_NON_BACKED_ENUM`。`Reset` 与 `ResetForReuse` 清除记录。

**限制和升级**

- 编码和解码的深度含义有差异。`json_encode([], depth: 1)` 成功，`json_decode('[]', depth: 1)` 返回深度错误。非空输入的解码和校验深度须在 `1..2147483647`。编码深度按 32 位有符号参数处理。
- JSON 容器嵌套另有 1,024 层硬限制，包括 `jsonSerialize` 中发起的嵌套操作。构建的数组和对象受 `MaxArray` 约束，重复键仍需解析。校验不分配结果容器。标量扫描、输出、缩进、替换字符、字段和预留空间计入相应预算，失败不退还。`json_encode` 返回字符串，不消耗 `MaxOutput`，把结果 `echo` 出来才会消耗。超限用 [`php.ErrLimit`](OPERATIONS.md) 判断，不受 JSON 标志影响。
- 深层数组在 Go 与 VM 之间传递时还要通过[宿主值检查](../vm.go)。该检查从根部记深度 0，进入嵌套容器时加 1，超过 256 会被拒绝。深度较大的数据可以直接在 PHP 内处理，将最终的字符串或标量交给 Go。
- 所列函数支持位置实参及 PHP 命名实参。`strlen` 也遵守 `strict_types`。弱类型标量转换、弃用提示和参数错误文本未覆盖 PHP 所有细节。升级前移除与新增内建名称冲突的全局声明和 Go 绑定，或将业务函数改为带命名空间的名称。`JsonException`、`JsonSerializable`、`JSON_*` 中已实现的名称也已由 VM 提供。

## 可选 SIMD

默认构建适合先验证脚本。若请求以较长的混合 UTF-8、UTF-16 或 JSON 字符串为主，可在部署机器上用实际输入做一次[对照测试](BENCHMARKING.md#会话类文本与-simd)。本机上的[短消息预览](EMBEDDING_BENCH.md#preview)没有稳定收益。[文本明细](EMBEDDING_BENCH.md#text)列出各类输入的分配和耗时，另有[关闭 AVX2 的对照](EMBEDDING_BENCH.md#portable)。

```sh
go test ./...
GOEXPERIMENT=simd go test ./...
GOEXPERIMENT=simd go run ./examples/json
```

| 构建与运行环境 | 可用实现 |
| --- | --- |
| 默认构建，或加 `-tags purego` | 通用 Go 代码，使用字节和整字扫描 |
| Go 1.26 或 1.27，`GOEXPERIMENT=simd`，amd64 且支持 AVX2 | [`simd/archsimd`](../scan_simd_amd64.go) 扫描 UTF-8 和 JSON 字符串、统计 UTF-16 代理对、转换 ASCII 大小写 |
| Go 1.27，`GOEXPERIMENT=simd`，上述 AVX2 路径不可用 | [`simd`](../scan_portable.go) 有硬件向量实现时扫描 UTF-8 和 JSON 字符串、统计 UTF-16 代理对、查找和转换 ASCII 大小写。使用运行时向量宽度 |

启用实验构建后仍在运行时检查 CPU。两条向量路径都使用有界栈缓冲，未完成的字符和尾部交回通用实现。没有硬件向量实现时跳过实验路径。下表为开始尝试向量处理的最小字节数，实际还取决于内容、选项和剩余区段。

| 操作 | AVX2 | Go 1.27 通用 `simd` |
| --- | ---: | ---: |
| `mb_strlen` 的 UTF-8 计数和 `mb_substr` 的 UTF-8 定位、截取 | 128 | 768 |
| `mb_strlen` 的 UTF-16 代理对计数 | 256 | 768 |
| ASCII 大小写的未改动前缀 | 768 | 1,024 |
| ASCII 大小写转换 | 192 | 64 |
| JSON 普通字符串片段 | 连续三字节前缀之外已扫描至少 256，还剩至少 1,024 | 同左 |

- UTF-8 的连续三字节字符优先按 8 个一组检查。`mbstring` 长度计算允许不完整前缀，截取和 JSON 需要定位错误字节，两者使用不同的判断条件。
- UTF-16 计数等于完整单元数加上可能的尾字节，再减去有效代理对数。跨缓冲区时保留相邻单元。AVX2 一次处理 16 个单元，通用向量按实际宽度处理，普通实现一次检查四个位置。
- JSON 遇到转义、控制字符或非法序列时，回到逐字节检查。已扫描的片段长度在 192 至 1,023 字节之间时，本次轮询窗口不再尝试向量扫描。通用向量路径的上限是 2,559 字节。`WithOptimizations(false)` 关闭 VM 执行计划和 [JSON 列表与短记录批处理](OPTIMIZER.md)。要禁用实验向量实现，使用默认构建或加 `-tags purego`。
- 在 Linux amd64 上执行 `python3 -I scripts/bench-text.py --simd --no-avx2` 可单独比较通用向量路径。该开关同时对两份 Go 测试程序禁用 AVX2。正式部署仍需在目标硬件复测。

这些标准库接口仍是实验功能，建议固定 Go 工具链。不要手工设置 `-tags goexperiment.simd`。启用方式见 [Go 1.26](https://go.dev/doc/go1.26) 和 [Go 1.27](https://go.dev/doc/go1.27) 的发布说明。[测试命令](TESTING.md) · [内置函数对照](EMBEDDING_BENCH.md#text) · [消息预览吞吐](EMBEDDING_BENCH.md#preview)

PHP 手册可查 [mb_strlen](https://www.php.net/manual/en/function.mb-strlen.php)、[mb_substr](https://www.php.net/manual/en/function.mb-substr.php)、[json_encode](https://www.php.net/manual/en/function.json-encode.php)、[json_decode](https://www.php.net/manual/en/function.json-decode.php)、[json_validate](https://www.php.net/manual/en/function.json-validate.php) 和 [json_last_error](https://www.php.net/manual/en/function.json-last-error.php)。
