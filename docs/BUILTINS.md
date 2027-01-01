# 内置函数手册（103 个）

在仓库根目录运行。默认逐项验证示例，再运行 [Go 绑定](../examples/builtins/main.go) 和 [订单脚本](../examples/builtins/orders.php)。

```bash
go run ./examples/builtins
go run ./examples/builtins -list
go run ./examples/builtins array_column
go run ./examples/errors -all
```

Go 通过 `php.BuiltinNames()` 取得按名称排序的独立切片。它只列出内置全局函数，排除宿主绑定、PHP 声明、方法和 `isset`、`empty`、`require` 等语言结构。升级前检查同名 Go 绑定，见 [迁移说明](UPGRADING.md)。

每行在新 VM 中执行，用 `===` 校验末尾表达式，数组会同时比较类型、键和值的顺序。`&` 标记可写参数，方括号表示可以省略的参数，`...` 表示可变参数。支持固定形参的命名传参，不能使用未知参数名填充可变参数。实参个数、类型、取值或引用错误可在 PHP 中捕获，见 [错误处理](ERRORS.md)。资源限制由 Go 处理。

本表以 64 位 PHP 8.5 为对照，列出本项目实现的范围。差异见 [兼容性](COMPATIBILITY.md#builtins)。由 [示例清单](../examples/builtins/catalog.go) 生成，修改后运行 `go run ./examples/builtins -markdown > docs/BUILTINS.md`。

## 有序数组

`count` 接受数组和 `Countable`。只有数组会递归计数。`array_key_exists` 区分缺键与值为 `null`，`array_search` 要用 `=== false` 判断未命中。键的转换、删除、追加和引用见 [数组约定](ARRAYS.md)。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `count($value, $mode = COUNT_NORMAL)` | `count(value: [1, [2, 3]], mode: COUNT_RECURSIVE)` | `4` |
| `array_keys($array [, $filter_value, $strict = false])` | `$a = ['b' => 2, 'a' => '2']; $a['b'] = '2'; array_keys($a, '2', true)` | `['b', 'a']` |
| `array_values($array)` | `$a = [8 => 'x', 'k' => 'y']; array_values($a)` | `['x', 'y']` |
| `array_is_list($array)` | `array_is_list([1 => 'x', 0 => 'y'])` | `false` |
| `array_key_exists($key, $array)` | `array_key_exists('x', ['x' => null])` | `true` |
| `in_array($needle, $haystack, $strict = false)` | `in_array('1', [1], true)` | `false` |
| `array_key_first($array)` | `array_key_first([7 => 'x', 3 => 'y'])` | `7` |
| `array_key_last($array)` | `array_key_last([])` | `null` |
| `array_search($needle, $haystack, $strict = false)` | `array_search(1, ['1', 'x' => 1], true)` | `'x'` |

## 数组的截取、组合与去重

`array_slice` 按位置截取，负数从尾部计算。它和 `array_reverse` 默认只重编整数键，`array_chunk` 默认重编所有键。`array_merge` 遇到同名字符串键时原位覆盖。`array_replace` 保留整数键及字符串键，后面的值覆盖同名键，嵌套数组整体替换。`array_column` 跳过缺少目标列的行。`array_diff` 和 `array_intersect` 按字符串值比较，保留首个数组的键。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `array_slice($array, $offset, $length = null, $preserve_keys = false)` | `array_slice([5 => 'A', 'k' => 'B', 7 => 'C'], -2)` | `['k' => 'B', 0 => 'C']` |
| `array_reverse($array, $preserve_keys = false)` | `array_reverse(['a' => 1, 9 => 2], true)` | `[9 => 2, 'a' => 1]` |
| `array_chunk($array, $length, $preserve_keys = false)` | `array_chunk(['k' => 1, 2, 3], 2)` | `[[1, 2], [3]]` |
| `array_merge(...$arrays)` | `array_merge([8 => 'a', 'x' => 1], ['x' => 2, 'b'])` | `['a', 'x' => 2, 'b']` |
| `array_replace($array, ...$replacements)` | `array_replace([8 => 'a', 'x' => 1], ['x' => 2, 'b'])` | `[8 => 'a', 'x' => 2, 0 => 'b']` |
| `array_column($array, $column_key, $index_key = null)` | `$rows = [['id' => 7, 'qty' => 2], ['id' => 3]]; array_column($rows, 'qty', 'id')` | `[7 => 2]` |
| `array_combine($keys, $values)` | `array_combine(['b', 'a'], [2, 1])` | `['b' => 2, 'a' => 1]` |
| `array_flip($array)` | `array_flip(['a' => 7, 'b' => 7])` | `[7 => 'b']` |
| `array_unique($array, $flags = SORT_STRING)` | `array_unique([1, '1', 2])` | `[0 => 1, 2 => 2]` |
| `array_diff($array, ...$arrays)` | `array_diff(['a' => 1, 'b' => 2], ['1'])` | `['b' => 2]` |
| `array_intersect($array, ...$arrays)` | `array_intersect([3, '2', 1], [2, 4])` | `[1 => '2']` |

## 数组回调与聚合

`array_map` 传入一个数组时保留键，多个数组时按位置配对，缺项补 `null`。即便调用处启用了 `strict_types`，内置数组函数的回调也按弱类型规则接收值。显式引用元素可写回，普通元素传给引用形参只改临时副本，并可触发[诊断](DIAGNOSTICS.md)。`array_filter` 保留原键，省略回调时按 PHP 真值过滤。`ARRAY_FILTER_USE_KEY` 仅传键，`ARRAY_FILTER_USE_BOTH` 依次传值和键。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `array_map($callback, $array, ...$arrays)` | `array_map(null, [1, 2], ['A'])` | `[[1, 'A'], [2, null]]` |
| `array_filter($array, $callback = null, $mode = 0)` | `array_filter([0, 1, 2], fn($v) => $v > 1)` | `[2 => 2]` |
| `array_reduce($array, $callback, $initial = null)` | `array_reduce([2, 3], fn($p, $v) => $p * $v, 1)` | `6` |
| `array_sum($array)` | `array_sum([2, '3', 0.5])` | `5.5` |

## 排序

排序函数通过引用改写数组，成功返回 `true`。示例检查排序后的内容。`sort`、`rsort` 和 `usort` 重编全部键，`array_multisort` 重编整数键。相等项保留输入顺序。具体标志与限制见 [排序表](COMPATIBILITY.md#sort)。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `sort(&$array, $flags = SORT_REGULAR)` | `$a = ['x' => 3, 'y' => 1]; sort($a); $a` | `[1, 3]` |
| `rsort(&$array, $flags = SORT_REGULAR)` | `$a = [1, 3]; rsort($a); $a` | `[3, 1]` |
| `asort(&$array, $flags = SORT_REGULAR)` | `$a = ['b' => 2, 'a' => 2, 'c' => 1]; asort($a); $a` | `['c' => 1, 'b' => 2, 'a' => 2]` |
| `arsort(&$array, $flags = SORT_REGULAR)` | `$a = ['x' => 1, 'y' => 3]; arsort($a); $a` | `['y' => 3, 'x' => 1]` |
| `ksort(&$array, $flags = SORT_REGULAR)` | `$a = ['b' => 1, 'a' => 2]; ksort($a); $a` | `['a' => 2, 'b' => 1]` |
| `krsort(&$array, $flags = SORT_REGULAR)` | `$a = ['a' => 2, 'b' => 1]; krsort($a); $a` | `['b' => 1, 'a' => 2]` |
| `natsort(&$array)` | `$a = ['x10', 'x2']; natsort($a); $a` | `[1 => 'x2', 0 => 'x10']` |
| `natcasesort(&$array)` | `$a = ['A10', 'a2']; natcasesort($a); $a` | `[1 => 'a2', 0 => 'A10']` |
| `usort(&$array, $callback)` | `$a = [3, 1]; usort($a, fn($x, $y) => $x <=> $y); $a` | `[1, 3]` |
| `uasort(&$array, $callback)` | `$a = [7 => 3, 4 => 1]; uasort($a, fn($x, $y) => $x <=> $y); $a` | `[4 => 1, 7 => 3]` |
| `uksort(&$array, $callback)` | `$a = ['x' => 1, 'z' => 2]; uksort($a, fn($x, $y) => $y <=> $x); $a` | `['z' => 2, 'x' => 1]` |
| `array_multisort(&$array, ...&$rest)` | `$a = [2, 1]; $b = ['x', 'y']; array_multisort($a, SORT_ASC, $b); [$a, $b]` | `[[1, 2], ['y', 'x']]` |

## 字符串

`strlen`、`substr` 和 `strpos` 按字节处理，`strtolower` 与 `strtoupper` 只变换 ASCII 字母。`mb_` 默认使用 UTF-8，按码点处理，不按字素簇。`strpos`、`mb_strpos` 的未命中值为 `false`。各函数的编码范围见 [文本与 JSON](TEXT_JSON.md)。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `strlen($string)` | `strlen('A中')` | `4` |
| `mb_strlen($string, $encoding = null)` | `mb_strlen('A中', 'UTF-8')` | `2` |
| `substr($string, $offset, $length = null)` | `substr('A中', 1, 3)` | `'中'` |
| `mb_substr($string, $start, $length = null, $encoding = null)` | `mb_substr('A中📦', -2, 1)` | `'中'` |
| `strpos($haystack, $needle, $offset = 0)` | `strpos('ABC', 'A')` | `0` |
| `str_contains($haystack, $needle)` | `str_contains('订单已发货', '发货')` | `true` |
| `str_starts_with($haystack, $needle)` | `str_starts_with('ID-10', 'ID-')` | `true` |
| `str_ends_with($haystack, $needle)` | `str_ends_with('a.php', '.php')` | `true` |
| `strtolower($string)` | `strtolower('Ab中')` | `'ab中'` |
| `strtoupper($string)` | `strtoupper('Ab中')` | `'AB中'` |
| `mb_strpos($haystack, $needle, $offset = 0, $encoding = null)` | `mb_strpos('茶📦A', 'A')` | `2` |
| `mb_strtolower($string, $encoding = null)` | `mb_strtolower('ΟΣ')` | `'ος'` |
| `mb_strtoupper($string, $encoding = null)` | `mb_strtoupper('Straße')` | `'STRASSE'` |

## 清理、拆分与替换

`trim` 的字符清单按字节解释，支持 `a..z`。默认清除空格、制表符、换行、回车、NUL 和垂直制表符。`explode` 保留空段，负数限制去掉末尾的若干段。`implode` 也可只传数组。`str_replace` 按搜索顺序替换，计数参数必须可写。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `trim($string [, $characters])` | `trim('  Go PHP  ')` | `'Go PHP'` |
| `ltrim($string [, $characters])` | `ltrim('009ABC', '0..9')` | `'ABC'` |
| `rtrim($string [, $characters])` | `rtrim('/v1///', '/')` | `'/v1'` |
| `explode($separator, $string, $limit = PHP_INT_MAX)` | `explode(',', 'a,,b,c', -1)` | `['a', '', 'b']` |
| `implode($separator, $array = null)` | `implode('-', ['A', 'B'])` | `'A-B'` |
| `str_replace($search, $replace, $subject, &$count = null)` | `$n = 0; $s = str_replace('a', 'b', 'aba', $n); [$s, $n]` | `['bbb', 2]` |

## 数学与格式化

`min`、`max` 支持单个非空数组或多个值，比较相等时保留先出现的值。`intdiv` 向零截断，`ceil`、`floor` 和 `round` 返回浮点数。`round` 支持四个 `PHP_ROUND_HALF_*` 常量以及八个 `RoundingMode` 枚举项。`sprintf` 按字节计算宽度，按 C 区域规则格式化，浮点精度上限为 53。负数位的 `number_format` 会舍入到小数点左侧。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `min($value, ...$values)` | `min([7, 2, 4])` | `2` |
| `max($value, ...$values)` | `max('7', 7, 4)` | `'7'` |
| `intdiv($num1, $num2)` | `intdiv(-7, 3)` | `-2` |
| `abs($num)` | `abs(-12)` | `12` |
| `round($num, $precision = 0, $mode = RoundingMode::HalfAwayFromZero)` | `round(2.5, mode: RoundingMode::HalfEven)` | `2.0` |
| `ceil($num)` | `ceil(-1.3)` | `-1.0` |
| `floor($num)` | `floor(-1.3)` | `-2.0` |
| `number_format($num, $decimals = 0, $decimal_separator = '.', $thousands_separator = ',')` | `number_format(1234.5, 2)` | `'1,234.50'` |
| `sprintf($format, ...$values)` | `sprintf('%s-%04d', 'P', 7)` | `'P-0007'` |

## JSON

默认解码失败和合法 JSON 的 `null` 都可能返回 `null`。可用 `JSON_THROW_ON_ERROR` 抛出 `JsonException`，抛错模式不会更新上一次的 `json_last_error()`。标志、深度和对象规则见 [文本与 JSON](TEXT_JSON.md)。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `json_encode($value, $flags = 0, $depth = 512)` | `json_encode(['名' => '李'], JSON_UNESCAPED_UNICODE)` | `'{"名":"李"}'` |
| `json_decode($json, $associative = null, $depth = 512, $flags = 0)` | `json_decode('{"id":7}', true)` | `['id' => 7]` |
| `json_validate($json, $depth = 512, $flags = 0)` | `json_validate('{"id":}')` | `false` |
| `json_last_error()` | `json_decode('{'); json_last_error()` | `4` |
| `json_last_error_msg()` | `json_decode('{'); json_last_error_msg()` | `'Syntax error'` |

## 类型、转换和函数查询

`function_exists` 查询内置函数、当前 VM 的 Go 绑定和已声明的 PHP 函数。`is_callable` 默认按当前作用域检查，`$syntax_only` 为 `true` 时只检查形式。第三个参数接收显示名称，名称存在不代表可调用。`intval` 的进制只影响字符串。`get_class()` 在类外必须传对象。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `gettype($value)` | `gettype(42)` | `'integer'` |
| `get_debug_type($value)` | `get_debug_type(42)` | `'int'` |
| `get_class([$object])` | `class Product {} get_class(new Product())` | `'Product'` |
| `is_array($value)` | `is_array([])` | `true` |
| `is_null($value)` | `is_null(null)` | `true` |
| `is_bool($value)` | `is_bool(0)` | `false` |
| `is_int($value)` | `is_int('7')` | `false` |
| `is_float($value)` | `is_float(7.0)` | `true` |
| `is_string($value)` | `is_string('0')` | `true` |
| `is_numeric($value)` | `is_numeric('1e3')` | `true` |
| `is_object($value)` | `is_object(new stdClass())` | `true` |
| `is_scalar($value)` | `is_scalar(false)` | `true` |
| `is_countable($value)` | `is_countable([])` | `true` |
| `is_iterable($value)` | `is_iterable(new stdClass())` | `false` |
| `is_callable($value, $syntax_only = false, &$callable_name = null)` | `is_callable(fn($n) => $n + 1)` | `true` |
| `intval($value, $base = 10)` | `intval('0xff', 0)` | `255` |
| `floatval($value)` | `floatval('2.5')` | `2.5` |
| `boolval($value)` | `boolval('0')` | `false` |
| `strval($value)` | `strval(42)` | `'42'` |
| `function_exists($function)` | `function_exists(function: 'MB_STRLEN')` | `true` |

## 类型查询和 SPL 自动加载

类型存在性查询将 `$autoload` 设为 `false` 时只查已加载类型。`method_exists`、`property_exists` 和允许类名的 `is_a` 可能触发自动加载。`method_exists` 不代表方法在当前作用域可调用。SPL 仅读取宿主提供的模块或虚拟文件，示例使用全新 VM。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `class_exists($class, $autoload = true)` | `class Cart {} class_exists('Cart', false)` | `true` |
| `interface_exists($interface, $autoload = true)` | `interface Rate {} interface_exists('Rate', false)` | `true` |
| `trait_exists($trait, $autoload = true)` | `trait Tag {} trait_exists('Tag', false)` | `true` |
| `enum_exists($enum, $autoload = true)` | `enum State { case Paid; } enum_exists('State', false)` | `true` |
| `method_exists($object_or_class, $method)` | `class RatePlan { private function fee() {} } method_exists('RatePlan', 'fee')` | `true` |
| `property_exists($object_or_class, $property)` | `class Item { public $id = null; } property_exists(new Item(), 'id')` | `true` |
| `is_a($object_or_class, $class, $allow_string = false)` | `is_a('RuntimeException', 'Exception', true)` | `true` |
| `spl_autoload_register($callback = null, $throw = true, $prepend = false)` | `spl_autoload_register(fn($name) => null)` | `true` |
| `spl_autoload_unregister($callback)` | `$f = fn($name) => null; spl_autoload_register($f); spl_autoload_unregister($f)` | `true` |
| `spl_autoload_functions()` | `spl_autoload_register(); spl_autoload_functions()` | `['spl_autoload']` |
| `spl_autoload_call($class)` | `$seen = ''; spl_autoload_register(function ($n) use (&$seen) { $seen = $n; }); spl_autoload_call('DemoMissing'); $seen` | `'DemoMissing'` |
| `spl_autoload($class, $file_extensions = null)` | `spl_autoload('UnloadedExample', '.php'); class_exists('UnloadedExample', false)` | `false` |

## 迭代器

两者都接受数组和 `Traversable`。遍历会推进迭代器并可能耗尽生成器。`iterator_to_array` 保留键时，重复键的后值覆盖前值，设为 `false` 则按遍历顺序收集所有值。

| 签名 | PHP 示例 | 预期结果 |
| --- | --- | --- |
| `iterator_to_array($iterator, $preserve_keys = true)` | `function tags() { yield 'k' => 1; yield 'k' => 2; } iterator_to_array(tags(), false)` | `[1, 2]` |
| `iterator_count($iterator)` | `function units() { yield 3; yield 4; } iterator_count(units())` | `2` |
