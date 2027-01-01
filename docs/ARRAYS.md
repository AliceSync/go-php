# 数组顺序与 Go 传值

go-php 的数组按插入顺序保存整数键和字符串键。`foreach`、`array_keys`、`array_values` 和 Go 的 `PairAt(i)`、`Pairs()` 按同一顺序读取。**覆盖不移位，删除后重插排在末尾。** 排序后按新的顺序遍历。

[键转换](#keys) · [追加与重建](#append) · [遍历与引用](#iterate) · [Go 示例](#host) · [排序函数表](COMPATIBILITY.md#sort) · [复测方法](TESTING.md#array-checks)

```php
<?php
$a = ['b' => 10, 2 => 20, 'a' => 30];
$a['b'] = 99;       // 键序仍为 ['b', 2, 'a']
unset($a[2]);
$a[2] = 88;         // 重新插入，排到 'a' 后面
$a[] = 100;
return array_keys($a); // ['b', 'a', 2, 3]
```

<a id="keys"></a>

## 键转换与冲突

普通十进制整数字符串在 `int64` 范围内会转成整数键。键先转换，再判断是否已存在。`['8' => 'a', 'x' => 'b', 8 => 'c']` 只有两项，结果为 `[8 => 'c', 'x' => 'b']`。Go 的 `php.Array` 和 `Lookup` 也使用这套规则。

| 输入键 | 存储键 |
| --- | --- |
| `"0"`、`"8"`、`"-8"` | 整数 `0`、`8`、`-8` |
| `"08"`、`"+8"`、`"-0"`、`" 8"`、`"8.0"`、`"1e3"`、超出 `int64` 的十进制串 | 保持字符串 |
| `false`、`true`、`1.9`、`-1.9` | 整数 `0`、`1`、`1`、`-1` |
| `null` | 空字符串 `""` |
| 数组或对象 | 写下标时抛出 `TypeError`，`php.Array` 返回错误，`Lookup` 返回 `ok=false` |

缺键时直接读取返回 `null`，go-php 不输出缺键警告。`isset($a[$k])` 对缺键和已有的 `null` 都返回 `false`。要区分两者，用 `array_key_exists($k, $a)` 或 Go 的 `v.Lookup(k)`，已有的 `null` 对应 `ok=true`。

PHP 自 [8.1](https://www.php.net/manual/en/migration81.deprecated.php) 起弃用会损失精度的隐式浮点转整数，自 [8.5](https://www.php.net/manual/en/migration85.deprecated.php) 起弃用 `null` 下标和传给 `array_key_exists` 的 `null` 键。go-php 仍会转换，不输出弃用提示。

<a id="append"></a>

## 追加、合并与比较

向新数组直接追加时从 `0` 开始。`$a[]` 使用数组记录的下一个整数键，写入更大的整数键会推进该位置。`unset` 本身保留追加位置和其他键的顺序。首个整数键为 `-5` 时，下一项用 `-4`，遵循 [PHP 8.3 起的规则](https://www.php.net/manual/en/language.types.array.php)。`PHP_INT_MAX` 已占用时继续追加会抛出 `Error`。

**可见键值相同，下一次追加的键仍可能不同。** `array_is_list` 只看当前键是否按顺序为 `0` 到 `n-1`，空数组也为真。`array_values` 按当前顺序取值并从 `0` 重新编号。

```php
<?php
$a = ['keep', 7 => 'drop'];
unset($a[7]);
$b = array_values($a);
$same = ($a === $b);
$a[] = 'new';
$b[] = 'new';
return [$same, array_keys($a), array_keys($b)]; // [true, [0, 8], [0, 1]]
```

连续整数键的数组删除末尾后，直接追加与先写回一个较小的整数键，结果可能不同。以下两行各自从 `$a = [0, 1, 2, 3, 4]; unset($a[4], $a[3]);` 开始。

| 后续操作 | `array_keys($a)` |
| --- | --- |
| `$a[] = 7;` | `[0, 1, 2, 5]` |
| `$a[3] = 6; $a[] = 7;` | `[0, 1, 2, 3, 4]` |

在 PHP 的混合键存储中，写回较小的整数键不会回退追加位置。即使后来删除了字符串键，存储方式也可能保留。需要连续编号时显式调用 `array_values`。

空表真正分离后会重新初始化存储。例如先执行 `$a = [90 => 1]; unset($a[90]); $b = $a;`。直接对 `$b` 追加仍用键 `91`。若改为先写 `$b[0] = 3;` 再追加，原变量仍持有数组时得到键 `1`。若写入前先 `unset($a)`，唯一持有者保留原存储，追加键为 `91`。

外层数组的成员也可以是持有者。把上述空表放在 `$outer = [$a]`，再执行 `unset($a); $b = $outer[0]; $b[0] = 3; $b[] = 4;` 时，追加键仍为 `1`。经 Go 取得 `$outer` 再传回 VM 的结果相同。只有 Go 保留该值、PHP 中也已解除 `$outer` 时，写入前才只剩 `$b`。[嵌套持有者测试](../array_fast_path_test.go)

| [数组运算](https://www.php.net/manual/en/language.operators.array.php) | 顺序和冲突处理 |
| --- | --- |
| `$a + $b` | 保留左侧全部键值，再按右侧顺序追加左侧没有的键，整数键不重编 |
| `[...$a, ...$b]` | 整数键按目标数组的追加位置重新分配。重复字符串键以后面的值覆盖，保留首次位置 |
| `$a == $b` | 键相同，对应值宽松相等即可，忽略顺序 |
| `$a === $b` | 键序、键类型及对应值都须严格相同，不比较追加位置 |

**与 PHP 的差异**

- [PHP 数组展开](https://www.php.net/manual/en/language.types.array.php)在本 VM 支持数组和 `Traversable`，包括生成器、`Iterator` 和 `IteratorAggregate`。`[...$generator]` 逐项消费，整数键及能转换为整数键的字符串按追加顺序重排，重复字符串键覆盖原位置。需要自定键策略时用 `foreach`。
- `f(...$a)` 展开数组变量时，引用形参可写回对应元素。`...$a[0]` 和 `...$obj->items` 使用表达式的临时结果，其中原有的活跃引用仍可能共享。在 `f(...$a, ...$g($a))` 中，若展开时已知 PHP 函数、方法或内置函数的签名，按值形参取得当时的值，引用形参绑定当时的元素。后续实参替换整个 `$a` 不会改变已绑定的元素。
- 对需要自动加载或调用用户代码才能解析的目标，避免在求值其他实参时改写展开来源。Go 回调的 `Call.SetArg` 按展开时的原键重新定位当前数组变量。来源已不再是数组或原键已删除时，写回返回 `Error`。
- `f(...$generator)` 中的整数键提供位置参数，字符串键提供命名参数。重复名称、命名参数后出现位置参数、产出非整数且非字符串的键均会报错。把迭代器产出的值传给 PHP 或内置函数的引用形参会触发 [`DiagnosticByReference`](DIAGNOSTICS.md)，默认只改临时副本。Go 回调无法用 `Call.SetArg` 写回迭代器。多个展开来源之间的重名检查可能在其他实参表达式执行后才触发，避免依赖异常前的副作用顺序。
- 展开会占用步骤、数组容量和分配预算。已经结束的生成器不能重新展开，停在首次 `yield` 时会包含当前项。需要保留未读部分时用显式遍历。[展开实现](../spread.go) · [PHP 对照](../scripts/spread_reference_test.go)

## 内置函数如何处理键

[全部签名与可运行示例](BUILTINS.md) · [数组原生对照](../builtin_vectors_test.go)

| 操作 | 结果 |
| --- | --- |
| `array_keys`、`array_values`、`array_column` 省略索引列 | 结果从 0 连续编号。`array_keys` 可传过滤值和严格比较开关。提取列时忽略缺少目标列的行，保留显式 `null` |
| `array_key_first`、`array_key_last`、`array_search` | 返回实际键。空数组的首尾键为 `null`，搜索失败为 `false`，键 `0` 有效 |
| `array_slice`、`array_reverse` | 默认重编整数键，保留字符串键。传 `preserve_keys: true` 保留所有键。`array_chunk` 默认对每个分块重编全部键 |
| `array_merge`、`array_combine`、`array_flip` | 合并时所有整数键重排。重复字符串键、新组合键或翻转后的同名键在原位置覆盖。翻转时非整数且非字符串的值被跳过，可产生警告 |
| `array_replace` | 保留整数键和字符串键。按参数顺序覆盖已有键，在末尾插入新键。值为数组时替换整项 |
| `array_map`、`array_filter` | 单数组映射与过滤保留键。多数组映射按迭代位置配对，输出重新编号，较短输入补 `null`。普通元素按值传给回调，显式引用元素可通过引用形参更新原变量 |
| `array_diff`、`array_intersect`、`array_unique` | 保留输入键。前两者按字符串表示比较，去重默认按字符串比较。混合布尔、数字和字符串时，`SORT_REGULAR` 的宽松相等不一定有传递性 |
| `iterator_to_array` | 默认保留键，同键后值覆盖前值。传 `false` 则按访问顺序保留每个产出值 |

<a id="replace"></a>

### 按键覆盖与引用

`array_replace($array, ...$replacements)` 至少接收一个数组。首个数组提供原始键序和追加位置。后面的数组从左到右处理，重复的键取最后的值，键的位置不变。覆盖时替换结果中的成员，原引用指向的变量不受这次覆盖影响。新值本身是共享引用时，结果可继续通过它写回。

```php
$a = [8 => 2, 'cfg' => ['left' => 1]];
$x =& $a[8];
$y = 5;
$b = array_replace($a, [8 => &$y, 'cfg' => ['right' => 3], 12 => 4]);
$b[8] = 7;
// $x === 2, $y === 7
// $b === [8 => 7, 'cfg' => ['right' => 3], 12 => 4]
```

`array_merge` 会重编整数键。`$a[8] = 7` 则会直接修改 `$x`。当前未提供 `array_replace_recursive`。

### 集合比较与计数

`array_diff` 会先校验全部数组参数。首个数组为空时直接返回新的空数组。只有一项时先将该项转为字符串，再按顺序比较后续元素，命中后立即返回，不再调用后面对象的 `__toString`。未命中时保留原表及其追加位置，写入时才分离。

`array_keys` 和单数组 `array_map` 遇到空数组会保留它的追加位置。例如 `$a = [90 => 1]; unset($a[90]); $b = array_keys($a); $b[] = 2;` 得到 `[91 => 2]`。改用 `array_values($a)` 则得到 `[0 => 2]`。

`COUNT_RECURSIVE` 对同一个子数组出现在不同分支的情况分别计数。遇到当前路径上的循环引用时，计入该元素并停止向下递归，可通过 `DiagnosticCountRecursion` 观察。数组内的 `Countable` 对象按普通元素处理。

<a id="iterate"></a>

## 遍历、复制与引用

### 复制时机

`$b = $a` 先共享数组存储，写入时才分离被修改的路径。复制元素时，若只剩原数组的一个成员指向该引用单元，副本取得当前值。若还有变量、其他成员、属性、闭包或挂起的生成器持有该引用，副本仍共享它。对象按实例共享。

以下各行独立执行。统一从 `$a = [2, 3]; $x =& $a[0];` 开始，表中的操作完成后执行 `$b[0] = 9;`。

| 中间操作 | `[$a[0], $b[0]]` | 原因 |
| --- | --- | --- |
| `unset($x); $b = $a;` | `[2, 9]` | 唯一外部变量已经解绑 |
| `$b = $a; unset($x);` | `[2, 9]` | 解绑时两者仍是同一份存储 |
| `$y =& $x; unset($x); $b = $a;` | `[9, 9]` | `$y` 仍持有引用 |
| `$b = $a; $b[1] = 5; unset($x);` | `[9, 9]` | 第一次写入已产生两个持有引用的数组成员 |
| `$b = [...$a]; unset($x);` | `[9, 9]` | 展开时就复制了成员 |

`array_values($a)` 对连续且追加位置紧随尾部的紧凑数组可推迟复制。`array_merge([], $a)` 和 `array_merge($a, [])` 对紧凑连续键或纯字符串键也可推迟复制，并保留原追加位置。`array_merge($a)`、`array_slice($a, 0)` 和 `array_replace($a)` 在调用时决定复制后保留的引用。`iterator_to_array($a, false)` 始终在调用时复制成员。`array_map(null, $a, $b)` 将各列原有的引用单元放入对应行。[PHP 8.5 对照](../array_native_reference_test.go)

键重编为连续整数后，后续的复制时机仍可能不同。以 `$a = [7, 8, 9]; unset($a[1]);` 开始，下表两种合并都得到 `[7, 9]`。随后执行 `$x =& $q[0]; $v = array_values($q); unset($x); $v[0] = 11;`。

| 合并 | `$q[0]` | 原因 |
| --- | ---: | --- |
| `$q = array_merge([], $a);` | 11 | 首个数组是新空表，合并结果使用混合存储，`array_values` 立即复制成员 |
| `$q = array_merge($a, []);` | 7 | 首个数组仍使用紧凑存储，合并结果可推迟复制到 `$v` 写入时 |

对已删除全部元素的数组排序仍保留原追加位置。`sort` 等值排序可能把独占的空紧凑表转为混合表。多个变量按值共享时，排序前的分离会重新初始化空表的存储。[排序与空表测试](../array_reference_test.go)

### 引用回调的写回

`unset($x)` 解除了变量绑定，原数组中的引用单元仍可能存在。以 `$a = [1, 2, 3]; foreach ($a as &$x) {} unset($x);` 开始，分别执行下表操作，再调用 `array_map(static function (&$n) { return ++$n; }, $a);`。

| 调用前的操作 | 调用后的 `$a` | 原因 |
| --- | --- | --- |
| `$h = $a; unset($h); $a[0] = 1;` | `[2, 3, 4]` | 写入时只剩一份数组，三个元素仍可写回 |
| `$h = $a; $a[0] = 1;` | `[1, 2, 3]` | 写入时与 `$h` 分离，新表取得普通值 |
| `$h =& $a; sort($a);` | `[2, 3, 4]` | 同一变量的另一个名字不会导致分离 |
| `$a = array_replace($a);` | `[1, 2, 3]` | 调用时已经复制了成员 |

`array_filter` 的值参数遵循相同的写回规则。回调声明引用形参却收到普通值时，PHP 发出警告，修改留在回调内。VM 可通过 [`DiagnosticByReference`](DIAGNOSTICS.md) 记录这类警告。业务中需要逐项改写时，优先显式使用 `foreach` 引用遍历，循环后解绑。

### 遍历来源和循环变量

- `foreach ($a as $k => $v)` 按进入循环时的普通数组遍历。循环内向原数组追加或从中删除元素，不改变这次遍历的键序。
- `foreach ($a as $k => &$v)` 遍历可写数组。删除尚未访问的项会跳过它，追加的项可能被继续访问。每轮都追加可能耗尽预算。循环结束或 `break` 后，`$v` 仍可能引用最后访问的元素。复用变量前执行 `unset($v)`。[PHP 引用遍历说明](https://www.php.net/manual/en/control-structures.foreach.php)

按引用遍历时，下面几种操作对来源的影响不同。假设 `$a = [1, 2]`，在 `foreach ($a as &$v)` 的第一轮只执行一次表中操作。

| 第一轮操作 | 依次读到的值 |
| --- | --- |
| `$a = [5, 6];` | `1, 5, 6`，从新数组首项继续 |
| `$a = [];` | `1`，新数组为空 |
| `unset($a);` | `1, 2`，循环仍持有原来的数组 |
| `$x = [5, 6]; $a =& $x;` | `1, 2`，变量改绑到另一处，循环仍持有原来的数组 |

遍历尚未结束、外层数组或实参还在求值、回调还在处理输入时，这些临时值也可能持有元素引用。退出循环或异常展开后，已经失效的临时值不再计入。循环变量本身仍需按上面的规则单独解绑。

### 适用边界

引用检查以当前可达的 PHP 状态为准。仅由 Go 保存的句柄不单独计作 PHP 变量。直接自引用的数组和对象可保留到本次顶层调用结束。VM 不模拟 Zend 的循环回收调度。多对象互引、跨调用依赖回收时机、在同一轮中组合删除和多次重排的脚本需单独验证。[复制回归](../array_reference_test.go) · [遍历边界](../iteration_test.go)

<a id="host"></a>

## 在 Go 和 PHP 之间保留顺序

需要业务顺序或混合键时，给 `vm.Set` 传 `[]php.Pair`。`vm.Call` 的参数是 `php.Value`，可先用 `php.Array(pairs...)` 构建并检查错误。按[首页说明](../README.md)配置模块，运行下例。`asort` 按分数升序排列并保留键，同分的 `b` 仍在 `a` 前面。

```go
package main

import (
	"context"
	"fmt"
	"log"

	php "github.com/AliceSync/go-php"
)

func main() {
	vm := php.New()
	scores := []php.Pair{
		{Key: php.String("b"), Value: php.Int(10)},
		{Key: php.Int(2), Value: php.Int(5)},
		{Key: php.String("a"), Value: php.Int(10)},
	}
	if err := vm.Set("scores", scores); err != nil {
		log.Fatal(err)
	}
	v, err := vm.Eval(context.Background(), `asort($scores); return $scores;`)
	if err != nil {
		log.Fatal(err)
	}
	for _, p := range v.Pairs() {
		fmt.Println(p.Key.Kind(), p.Key.String(), p.Value.Int())
	}
}
```

```text
int 2 5
string b 10
string a 10
```

- `[]int` 和 `[]int64` 逐项复制到新分配的 PHP 顺序数组，键从 0 开始。之后修改 Go 切片不影响已经传入的值。[转换与存储测试](../array_layout_test.go)
- [Go 的 map 遍历顺序未指定](https://go.dev/ref/spec#For_range)。`php.FromGo` 对字符串键的 map **先按原始字符串的字节序排序，再转换键**。例如输入键为 `"2"`、`"10"`、`"08"`，得到 `["08", 10, 2]`。稳定排序遇到相等值时保留这个顺序。
- `[]map[string]any` 按切片顺序生成记录列表。相邻记录最多 8 个字段、键集合完全相同且都保留为字符串时，复用上一行排好的键，各行的值和数组存储独立。遇到数字键、字段变化或更大的记录时逐行排序。见[批量转换测试](../array_compact_test.go)。
- `p, ok := v.PairAt(i)` 读取从 0 开始的**遍历位置**。非数组、负数或越界返回 `false`。可按 `i < v.Len()` 顺序读取而无需分配整个切片。单项的引用和对象语义与 `Pairs()` 相同。分次读取不构成快照。
- 以[积分排名](SHOWCASE.md)的 `ranking/ties` 为例。脚本内部的 `$scores` 排序后前两个键是字符串 `"07"` 和整数 `7`。如果把 `$scores` 直接返回给 Go，`PairAt(1)` 取得键 `7` 和该队的胜、平场次，`Lookup(php.Int(1))` 则找不到键 `1`。示例实际返回的 `table` 是 `[队伍键, 积分]` 组成的列表，位置 1 对应 `[7,6]`。
- `v.Pairs()` 返回当前一层的有序浅拷贝，读出引用指向的值。修改返回切片不改原数组，嵌套的对象和引用仍可能共享。`php.Array(v.Pairs()...)` 从可见键重建，无法恢复已删除键留下的追加位置。后续还要追加时，直接传原来的 `php.Value` 可保留该位置。
- Go 的 `==` 不会逐项比较两个 PHP 数组。需要 PHP 的全等语义时在脚本中使用 `===`。跨 VM 只复用由标量和数组组成、无引用的只读数据。按引用 `foreach` 遍历过的数组可能仍被挂起的生成器修改，即使当前没有可见的引用单元，宿主也不能把带有该遍历标记的数组交给其他会话。需要跨会话传递时，从已核对的标量重建纯数据数组。[类型转换](USAGE.md#values) · [输入复用](PREPARED.md) · [执行限额](OPERATIONS.md#limits)
