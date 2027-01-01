# 与 PHP 的兼容性

目标是 64 位 PHP 8 的常用脚本语义。对照版本为 PHP 8.5.4 CLI。[956 条固定用例](../testdata/php85.json)覆盖选定的类型、顺序、输出和错误。另有[24 个可选 php-src 用例](TESTING.md)。[对象和生成器对照](DIFFERENTIAL.md)覆盖 128 组输入。[字符串和 JSON](TEXT_JSON.md)另有[原生对照](TESTING.md#reference)。测试只覆盖选定语义，不能推断其他 PHP 项目可以直接运行。

[迁移差异](#gaps) · [语言与对象](#language) · [数组与排序](#arrays) · [内置函数手册](BUILTINS.md) · [内置函数边界](#builtins) · [验证记录](TESTING.md)

<a id="gaps"></a>

## 迁移前先检查

### 能执行，但行为有差异

| 代码或场景 | go-php 的行为 | 迁移建议 |
| --- | --- | --- |
| `return $missing;`、`return ['x'=>1]['y'];` | 默认返回 `null`。可选诊断可记录未定义变量或缺键，也能将其提升为异常 | 用 `isset` 或 `??`。需要区分缺键和 `null` 时用 `array_key_exists` |
| `global $x; $x=10; return $GLOBALS['x'];` | 返回 `null`，没有自动维护的 `$GLOBALS` | 用 `global $x` 或显式传参 |
| 内置全局函数名 | 全局同名 Go 绑定或 PHP 声明冲突。`declare(strict_types=1)` 下 `strlen(22)` 抛 `TypeError` | 检查[重名问题](UPGRADING.md)，删除重复绑定或为业务函数加命名空间 |
| `echo 7;` | `Eval` 和 `Run` 返回 `null`。默认丢弃输出。`RunFile` 和被引入的模块无显式返回时得到整数 `1` | 用 `return` 传值，用 `WithOutput` 收集输出 |
| `return 42` | 无标签片段允许省略最后一个分号 | 与 PHP 共用文件时保留分号及 `<?php` 标签 |
| `include`、`include_once` | 缺失返回 `false`，路径非法和文件系统故障抛错。统一使用规范虚拟路径 | 挂载可信 [`fs.FS`](PROJECT.md) 并区分返回值与异常 |
| `spl_autoload_register` | PHP 回调先于项目索引和目录映射。内置名不能用 Go 覆盖 | 每个会话在入口注册。按[配置说明](PROJECT.md)迁移自定义加载器 |
| `require_one 'a.php';` | 本项目接受为 `require_once` 的别名 | 可移植脚本只用 `require_once` |
| `require_once` 后模块正文抛错 | 声明链接成功即登记，再次加载可能直接返回 `true` | 失败后用新 VM 重试。路径规则见[模块解析](ARCHITECTURE.md#modules) |
| 同一 VM 再次执行脚本 | 全局变量、静态成员、声明及加载记录仍在。重名声明报错 | 独立请求使用新 VM 或[自动重置的池](WEB.md#pool)。同一会话加载一次后用 `Call` |
| 生成器提前退出 | GC 不触发析构或 `finally`。强制终止会跳过清理 | Go 端调用 `CloseGenerator`，宿主资源用 Go 的 `defer` 释放 |
| 捕获异常 | 普通 PHP 异常可捕获。普通 Go 错误和输出失败也能捕获。超限、取消、显式中止、宿主 panic 和内部故障跳过处理器，无自动回滚 | 在 Go 检查[错误类别](OPERATIONS.md#errors)，自行管理事务 |
| 枚举声明 | 关联值类型错误、重复值等可能到首次访问时才报错 | 加载后测试 `cases()`、`from` 和 `tryFrom` |

[Go 错误观察器](ERRORS.md)报告匹配的捕获和最终失败。可选的 [Go 诊断接口](DIAGNOSTICS.md)按类别过滤 Warning 和 Notice，支持按级别提升为异常。未完整实现 PHP 的错误等级、警告输出或用户定义错误处理器。报错文字、触发阶段、异常栈和异常链可能与 PHP 不同。

### 会被拒绝或缺少实现

下表以未额外绑定函数的 VM 为准。`go_int` 一行使用 `func(int64) int64` 绑定。

| 示例 | 结果 | 替代方式 |
| --- | --- | --- |
| `eval`、反引号、`exit`、`die`、`__halt_compiler` | 编译时报 `ParseError` | 用登记过的 `require`、普通返回值或受控的 Go 接口 |
| `@strlen('a')`、`$$x`、`goto`、`#[A]`、匿名类 | 不支持这些语法，编译失败 | 显式分支、数组、命名类 |
| `function &ref(&$x){return $x;}` | 编译时报 `ParseError` | 用引用形参更新变量，按值返回 |
| `require 'config.php';`，未注册模块 | 未配置来源或找不到文件时报 `Error`。`include` 在文件缺失时默认返回 `false`，可启用诊断 | 通过 [`WithModules`、`WithProject` 或 `WithFS`](PROJECT.md) 授予读取权限 |
| `array_keys($a, strict: true)` | 跳过没有默认值的 `filter_value` 会抛 `ArgumentCountError` | 传入 `filter_value`，或只传数组 |
| 向 Go 绑定传命名实参 | 运行时报 `Error` | Go 绑定使用位置实参。内置固定形参和 PHP 函数可用命名实参 |
| `date(...)`、`fopen(...)`、`new Fiber(...)`、`PHP_VERSION` | 预置环境中没有这些函数、类或常量 | 审核后用 `Bind`、`Register` 或 `Define` 补充业务能力 |
| `go_int('7')` | 运行时报 `HostError`。字符串不会自动转成 Go 整数 | 校验后传入整数 `7` |
| `foreach (42 as $x) {}` | 运行时报 `TypeError`。按值遍历只接受数组或对象 | 先用 `is_array` 或 `is_object` 检查 |
| `$s='x'; $r=&$s[0];` | 运行时报 `Error` | 读取后显式写回 |

**运行环境**　不提供 Web SAPI、自动填充的 `$_GET`、`$_POST`、`$_SERVER`、Composer 自动加载、PHP 扩展加载、FFI、会话和数据库驱动。默认没有进程、文件或网络访问权限。宿主可通过 [Go 绑定](USAGE.md)主动授予能力。

**字节码**　只读写 go-php 的 [GPHO / GPHS](OPCODE.md) 和[自定义加密封装 GPHA](CUSTOM_SEAL.md)。无法导入 Zend OPcache、ionCube 或其他执行引擎的缓存，不支持恢复 VM 快照。

<a id="language"></a>

## 语言与对象

| 范围 | 已实现 | 主要限制 |
| --- | --- | --- |
| 词法和字符串 | 无标签片段、`<?php`、`<?=`、注释、Unicode 标识符、数字分隔符、常见进制与科学记数、单双引号、插值、heredoc、nowdoc | 前置普通文本用 `CompileTemplate`。字符串下标、长度和比较按字节 |
| 表达式 | 算术、幂、位运算、拼接、比较、全等、`<=>`、逻辑短路、三元、`??`、`??=`、复合赋值、增减、`instanceof` | 未实现管道运算符和错误抑制运算符 |
| 控制流 | `if`、`switch`、`match`、`while`、`do while`、`for`、`foreach`、多级 `break` 和 `continue`、常用冒号语法 | 不支持 `goto` |
| 作用域与引用 | 局部、`global`、静态局部、常量、`isset`、`empty`、`unset`、变量别名、引用形参、引用捕获、引用遍历和数组内引用 | 无引用返回、引用变参、引用解构、类型化属性或字符串偏移的长期引用。支持常见的遍历增删。复制时保留仍被共享的引用，解绑顺序及循环回收差异见[数组引用](ARRAYS.md#iterate) |
| 函数 | 命名、递归、条件声明、默认值、变参、数组和 `Traversable` 实参展开、PHP 函数与方法及内置固定形参的命名实参、闭包、箭头函数、可调用对象、`foo(...)` | [展开数组变量](ARRAYS.md#append)可写回元素。展开 `Traversable` 传给引用形参会产生诊断，只改临时副本。直接从 Go 调用时不能为引用形参传入 PHP 变量地址 |
| 类型 | 标量、`array`、`object`、类与接口、可空、联合、交集和 DNF 类型、`mixed`、`void`、`callable`、部分 `iterable`、`strict_types` | 只支持 `declare(strict_types=0)` 或 `declare(strict_types=1)`。交集项限类和接口名称，混合写作 `(A&B)\|C`。类型变型、弱转换及签名校验不完整 |
| 命名空间 | 分号或花括号形式、限定名、别名、`use`、`use function`、`use const`、[同类或混合分组导入](../namespace_test.go) | 名称展开受长度限制。支持 [SPL 自动加载和命名空间目录映射](PROJECT.md) |
| 类与继承 | 构造器、`stdClass`、属性提升、类型化属性、可见性、动态成员名、静态成员、类常量、`clone`、`?->`、单继承、抽象类、接口、`final`、`self`、`parent`、`static` | 部分编译期约束及延迟静态绑定有差异。无匿名类、属性钩子、非对称可见性和完整只读克隆规则 |
| trait 与协议 | 简单 trait 合并和类内覆盖。`Countable`、`Stringable`、`ArrayAccess`、`Iterator`、`IteratorAggregate`、`JsonSerializable` | 无 `insteadof` 和 trait 方法改名。接口签名校验不完整。无完整 SPL、反射或原生序列化 |
| 魔术方法 | `__construct`、`__clone`、`__toString`、`__invoke`、`__get`、`__set`、`__isset`、`__unset`、`__call`、`__callStatic` | 无自动 `__destruct` 调用。重载属性的间接写入有差异 |
| 魔术常量 | `__LINE__`、`__FILE__`、`__DIR__`、`__FUNCTION__`、`__CLASS__`、`__METHOD__`、`__TRAIT__`、`__NAMESPACE__` | 路径来自逻辑文件名。匿名函数名按 PHP 8.5 风格记录声明位置，其他版本可能不同 |
| 异常 | `throw`、`try/catch/finally`、多类型捕获、`Throwable`、`Exception`、`Error` 及部分派生类、[异常位置、代码、前序异常及栈](ERRORS.md) | 无完整原生异常类库，调用栈上限 32 层，省略参数 |
| 生成器 | 惰性 `yield`、带键产出、对数组或 `Traversable` 的 `yield from`、`send`、`throw`、`rewind`、`current`、`key`、`next`、`valid`、`getReturn`、数组与实参展开 | 无按引用产出。显式关闭会关闭直接委托的子生成器。`IteratorAggregate` 提供的游标按[普通遍历](ARCHITECTURE.md)处理。多方同时驱动同一子生成器的语义不完整 |
| 枚举 | 单元和 `int` / `string` 带值枚举、`name`、`value`、`cases`、`from`、`tryFrom`、方法、常量、接口、`UnitEnum`、`BackedEnum` | 单例身份限定在当前 VM 会话，重置后失效。支持 `enum_exists`，无枚举反射 |

`use Lib\{Reader, Writer as W, function parse, const LIMIT};` 会分别解析类、函数和常量的别名。限定名和展开后的复合类型最多 1,024 字节，单文件名称展开累计受 4 MiB 预算约束。交集类型要求对象同时匹配所有成员，联合中的交集项必须加括号。编译器检查词法重复和明显冗余，不会为此触发自动加载或推断完整继承关系。[类型测试](../types_test.go) · [PHP 8.5 对照](../scripts/types_reference_test.go)

<a id="arrays"></a>

## 数据、数组与排序

- 标量为 `null`、`bool`、`int64`、`float64`、字节字符串。普通整数算术溢出转浮点。`6 / 3` 返回整数，`5 / 2` 返回浮点。空串、`"0"` 和数值零的布尔值为假。
- 数字字符串支持正负号、十进制小数、科学记数及两端空白。前导数字转换和完整数字字符串判断使用不同规则。
- 数组按插入顺序遍历。覆盖同一键不移位，删除后重插排在末尾。支持负键续排、并集、展开和解构。`==` 忽略键序，`===` 检查键序和类型。对象 `===` 检查实例身份。递归比较有深度保护。
- 迁移时核对[键转换和弃用提示](ARRAYS.md#keys)、[删除后的追加位置](ARRAYS.md#append)和[按引用遍历](ARRAYS.md#iterate)。从 Go 传入混合键或有序记录时见 [`[]php.Pair` 示例](ARRAYS.md#host)。

<a id="sort"></a>

### 排序函数

排序将结果写回可写变量，成功返回 `true`。按 [PHP 8 的稳定排序规则](https://www.php.net/manual/en/array.sorting.php)，比较相等时保留输入顺序。比较器抛错时不提交本次重排，回调已产生的其他副作用会保留。

| 函数 | 比较内容 | 键处理 |
| --- | --- | --- |
| `sort`、`rsort` | 值，升序或降序 | 从 0 重编 |
| `asort`、`arsort` | 值，升序或降序 | 保留 |
| `ksort`、`krsort` | 键，升序或降序 | 保留 |
| `natsort`、`natcasesort` | 自然序，可忽略 ASCII 大小写 | 保留 |
| `usort` | 自定义值比较 | 从 0 重编 |
| `uasort`、`uksort` | 自定义值比较或键比较 | 保留 |
| `array_multisort` | 各列等长，按位置对齐。前一列相等时继续比较下一列 | 整数键从 0 重编，字符串键保留 |

- 可选模式的排序函数默认使用 `SORT_REGULAR`。`SORT_NUMERIC` 转成 `float64` 比较，可能把 `9007199254740992` 和 `9007199254740993` 判为相等。纯整数 ID 建议用默认模式。
- `SORT_STRING` 和 `SORT_NATURAL` 可配合 `SORT_FLAG_CASE` 忽略 ASCII 大小写。多列排序支持 `SORT_ASC` 和 `SORT_DESC`。`SORT_LOCALE_STRING` 固定采用 C 区域规则，按字节比较，遇到 NUL 停止。单数组排序不识别的整数模式回退到普通比较，多列排序会拒绝非法标志。

下面的数字排序保留了键和值的原始类型。字符串、整数和浮点数数值相等时按输入顺序排列。对应[测试向量](../testdata/php85.json)中的 `asort-ties-SORT_NUMERIC`。

```php
<?php
$a = ["a" => "10", "b" => 10, "c" => "10.0", "d" => "2", "e" => 2, "f" => 2.0];
asort($a, SORT_NUMERIC);
return array_keys($a); // ["d", "e", "f", "a", "b", "c"]
```

比较器应返回负整数、零或正整数。混合类型比较可能不满足传递性。对不一致或有副作用的比较器，不保证调用次数、顺序及最终结果与 PHP 一致。[排序实现](../sort.go) · [512 组双列排序对照](TESTING.md#reference) · [同分排名示例](../examples/embed/rank.php)

<a id="builtins"></a>

## 内置函数和常量

[103 个内置函数及示例](BUILTINS.md) · [执行错误](ERRORS.md) · [升级检查](UPGRADING.md)

| 范围 | 规则与限制 |
| --- | --- |
| 查询 | `function_exists` 按字面名称查询内置函数、Go 绑定及已声明的 PHP 函数，忽略 ASCII 大小写和单个前导反斜杠。不补当前命名空间，也不触发类加载。`method_exists`、`property_exists` 等类名查询可能触发自动加载 |
| 命名实参 | 按[固定形参名](BUILTINS.md)绑定，省略项使用默认值。未知名称通常抛 `Error`，内部可变参数不接收额外命名实参。直接从 Go 调用无法提供 PHP 变量地址 |
| 有序数组 | 键转换、重编、去重和引用规则见[数组说明](ARRAYS.md)。[`array_replace`](ARRAYS.md#replace) 按键浅覆盖，保留整数键。不支持 `array_replace_recursive`。`count` 接受数组和 `Countable`，递归模式只展开子数组 |
| 对象与迭代 | 可用 `Iterator` 或 `IteratorAggregate` 实现遍历，同一类不能同时实现两者。普通对象的可见属性可被 `foreach` 读取，`is_iterable` 只接受数组和 `Traversable`。`iterator_count` 会消耗迭代器 |
| `ArrayAccess` | 支持直接读取、赋值、追加、`isset`、`empty`、`??`、`unset`。不支持按引用返回偏移。对返回的数组间接修改不会写回，需取出后显式赋值。重载偏移上的复杂复合写入和引用行为须单独验证 |
| 可调用值 | 支持函数名、闭包、可调用对象、静态方法与二元数组。内部类只提供已实现的方法。闭包显示名、可见性和魔术调用组合可能与 Zend 不同。异常的 `message`、`code`、`file`、`line` 参与 `property_exists`，读取内容用 [Throwable 方法](ERRORS.md) |
| 数学和格式化 | `intdiv` 按整数向零截断。整数溢出、非有限数、极端精度及二进制浮点舍入应按业务数据复核。`sprintf` 使用字节宽度，支持 `s c d u o x X b e E f F g G h H %`、位置选择、宽度和精度，浮点精度上限 53。没有进程区域设置 |
| 文本和 JSON | [编码范围、无效序列、JSON 标志及深度](TEXT_JSON.md)。`mb_strpos` 遇到正偏移跨越已截断的 UTF-8 序列末端时抛 `ValueError` |
| 常量和枚举 | 排序标志、`COUNT_NORMAL`、`COUNT_RECURSIVE`、`ARRAY_FILTER_USE_KEY`、`ARRAY_FILTER_USE_BOTH`、`PHP_ROUND_HALF_*`、`RoundingMode`、[JSON 选项和错误常量](TEXT_JSON.md)、`PHP_INT_MIN`、`PHP_INT_MAX`、`PHP_INT_SIZE`（8）、`PHP_FLOAT_MAX`、`PHP_EOL`（LF）、`INF`、`NAN` |

`round` 的八种模式及负精度按 64 位 PHP 8.5 验证。[PHP 舍入说明](https://www.php.net/manual/en/function.round.php) [参考实现](https://github.com/php/php-src/blob/php-8.5.4/ext/standard/math.c#L156-L226) 精度绝对值大于 22 时，参考系统的数学库可能影响舍入临界点。这里固定采用对照机在 10²³ 和 10²¹⁰ 处的结果。

`number_format` 对绝对值至少 2⁵² 且落在有符号 64 位整数范围内的浮点数使用整数路径。[PHP 8.5.4 的数值分派](https://github.com/php/php-src/blob/php-8.5.4/ext/standard/math.c#L1292-L1312) 本项目按实测为浮点数生成至多 318 位小数，余位补零。精度和宽度仍受内存与步数限制。[位级与格式对照](../builtin_numeric_reference_test.go)

解释器限制优先于返回值和 PHP 异常。大数组、深层递归、超大格式宽度和高倍文本替换可能触发 `php.ErrLimit`。异常消息、弃用提示和边界输入的求值顺序不保证逐字匹配 PHP。
