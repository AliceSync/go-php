# 与 PHP 的兼容性

目标是 64 位 PHP 8 的常用脚本语义。对照版本为 PHP 8.5.4 CLI。[956 条固定用例](../testdata/php85.json)覆盖选定的类型、顺序、输出和错误。另有[24 个可选 php-src 用例](TESTING.md)。[对象和生成器对照](DIFFERENTIAL.md)覆盖 128 组输入。[字符串和 JSON](TEXT_JSON.md)另有[原生对照](TESTING.md#reference)。测试只覆盖选定语义，不能推断其他 PHP 项目可以直接运行。

[迁移差异](#gaps) · [语言与对象](#language) · [数组与排序](#arrays) · [内建函数清单](#builtins) · [验证记录](TESTING.md)

<a id="gaps"></a>

## 迁移前先检查

### 能执行，但行为有差异

| 代码或场景 | go-php 的行为 | 迁移建议 |
| --- | --- | --- |
| `return $missing;`、`return ['x'=>1]['y'];` | 默认返回 `null`。可选诊断可记录未定义变量或缺键，也能将其提升为异常 | 用 `isset` 或 `??`。需要区分缺键和 `null` 时用 `array_key_exists` |
| `global $x; $x=10; return $GLOBALS['x'];` | 返回 `null`，没有自动维护的 `$GLOBALS` | 用 `global $x` 或显式传参 |
| 内建字符串和 JSON 名称 | 全局同名 Go 绑定或 PHP 声明冲突。`declare(strict_types=1)` 下 `strlen(22)` 抛 `TypeError` | 检查[新增接口](TEXT_JSON.md)，删除重复绑定或为业务函数加命名空间 |
| `echo 7;` | `Eval` 和 `Run` 返回 `null`。默认丢弃输出。`RunFile` 和被引入的模块无显式返回时得到整数 `1` | 用 `return` 传值，用 `WithOutput` 收集输出 |
| `return 42` | 无标签片段允许省略最后一个分号 | 与 PHP 共用文件时保留分号及 `<?php` 标签 |
| `include`、`include_once` | 缺失返回 `false`，路径非法和文件系统故障抛错。统一使用规范虚拟路径 | 挂载可信 [`fs.FS`](PROJECT.md) 并区分返回值与异常 |
| `spl_autoload_register` | PHP 回调先于项目索引和目录映射。新增的内建名不再允许用 Go 注册同名函数 | 每个会话在入口注册。按[配置说明](PROJECT.md)迁移自定义加载器 |
| `require_one 'a.php';` | 本项目接受为 `require_once` 的别名 | 可移植脚本只用 `require_once` |
| `require_once` 后模块正文抛错 | 声明链接成功即登记，再次加载可能直接返回 `true` | 失败后用新 VM 重试。路径规则见[模块解析](ARCHITECTURE.md#modules) |
| 同一 VM 再次执行脚本 | 全局变量、静态成员、声明及加载记录仍在。重名声明报错 | 独立请求使用新 VM 或[自动重置的池](WEB.md#pool)。同一会话加载一次后用 `Call` |
| 生成器提前退出 | GC 不触发析构或 `finally`。强制终止会跳过清理 | Go 端调用 `CloseGenerator`，宿主资源用 Go 的 `defer` 释放 |
| 捕获异常 | 普通 PHP 异常可捕获。普通 Go 错误和输出失败也能捕获。超限、取消、显式中止、宿主 panic 和内部故障跳过处理器，无自动回滚 | 在 Go 检查[错误类别](OPERATIONS.md#errors)，自行管理事务 |
| 枚举声明 | 关联值类型错误、重复值等可能到首次访问时才报错 | 加载后测试 `cases()`、`from` 和 `tryFrom` |

[Go 错误观察器](ERRORS.md)报告匹配的捕获和最终失败。可选的 [Go 诊断接口](DIAGNOSTICS.md)提供七类 Warning 和 Notice，可按级别转为异常。未完整实现 PHP 的错误等级、警告输出或用户定义错误处理器。报错文字、触发阶段、异常栈和异常链可能与 PHP 不同。

### 会被拒绝或缺少实现

下表以未额外绑定函数的 VM 为准。`go_int` 一行使用 `func(int64) int64` 绑定。

| 示例 | 结果 | 替代方式 |
| --- | --- | --- |
| `eval`、反引号、`exit`、`die`、`__halt_compiler` | 编译时报 `ParseError` | 用登记过的 `require`、普通返回值或受控的 Go 接口 |
| `@strlen('a')`、`$$x`、`goto`、`#[A]`、匿名类 | 不支持这些语法，编译失败 | 显式分支、数组、命名类 |
| `function &ref(&$x){return $x;}` | 编译时报 `ParseError` | 用引用形参更新变量，按值返回 |
| `require 'config.php';`，未注册模块 | 未配置来源或找不到文件时报 `Error`。`include` 在文件缺失时默认返回 `false`，可启用诊断 | 通过 [`WithModules`、`WithProject` 或 `WithFS`](PROJECT.md) 授予读取权限 |
| `count(value: [1])` | 运行时报 `Error`。只为支持参数的自动加载、类型存在性、字符串和 JSON 内建函数提供命名实参 | 其他内建及 Go 绑定使用位置实参 |
| `count([1], 1)`、`array_keys([1], 1)`、`intval('ff', 16)` | 运行时报 `ArgumentCountError` | 查看下方支持的参数数量 |
| `date(...)`、`fopen(...)`、`new Fiber(...)`、`PHP_VERSION` | 预置环境中没有这些函数、类或常量 | 审核后用 `Bind`、`Register` 或 `Define` 补充业务能力 |
| `go_int('7')` | 运行时报 `HostError`。字符串不会自动转成 Go 整数 | 校验后传入整数 `7` |
| 解包自定义 `Traversable`，或要求生成器展开后仍传引用 | 不支持。可展开数组和生成器，生成器的值按值传递 | 用 `foreach` 显式收集数据。[展开规则](ARRAYS.md#append) |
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
| 作用域与引用 | 局部、`global`、静态局部、常量、`isset`、`empty`、`unset`、变量别名、引用形参、引用捕获、引用遍历和数组内引用 | 无引用返回、引用变参、引用解构、类型化属性或字符串偏移的长期引用。支持常见的遍历增删。复杂别名、遍历时另存副本再改写、显式引用全部解绑后的复制时机需要单独验证 |
| 函数 | 命名、递归、条件声明、默认值、变参、数组和生成器实参展开、PHP 函数与方法的命名实参、闭包、箭头函数、可调用对象、`foo(...)` | 直接从 Go 调用时不能为引用形参传入 PHP 变量地址 |
| 类型 | 标量、`array`、`object`、类与接口、可空、联合、交集和 DNF 类型、`mixed`、`void`、`callable`、部分 `iterable`、`strict_types` | 只支持 `declare(strict_types=0)` 或 `declare(strict_types=1)`。交集项限类和接口名称，混合写作 `(A&B)\|C`。类型变型、弱转换及签名校验不完整 |
| 命名空间 | 分号或花括号形式、限定名、别名、`use`、`use function`、`use const`、[同类或混合分组导入](../namespace_test.go) | 名称展开受长度限制。支持 [SPL 自动加载和命名空间目录映射](PROJECT.md) |
| 类与继承 | 构造器、`stdClass`、属性提升、类型化属性、可见性、动态成员名、静态成员、类常量、`clone`、`?->`、单继承、抽象类、接口、`final`、`self`、`parent`、`static` | 部分编译期约束及延迟静态绑定有差异。无匿名类、属性钩子、非对称可见性和完整只读克隆规则 |
| trait 与协议 | 简单 trait 合并和类内覆盖，普通对象可按身份传递 | 无 `insteadof` 和 trait 方法改名。无完整的 SPL、`ArrayAccess`、自定义迭代器、`Countable`、`Stringable`、反射或原生序列化 |
| 魔术方法 | `__construct`、`__clone`、`__toString`、`__invoke`、`__get`、`__set`、`__isset`、`__unset`、`__call`、`__callStatic` | 无自动 `__destruct` 调用。重载属性的间接写入有差异 |
| 魔术常量 | `__LINE__`、`__FILE__`、`__DIR__`、`__FUNCTION__`、`__CLASS__`、`__METHOD__`、`__TRAIT__`、`__NAMESPACE__` | 路径来自逻辑文件名。匿名函数名按 PHP 8.5 风格记录声明位置，其他版本可能不同 |
| 异常 | `throw`、`try/catch/finally`、多类型捕获、`Throwable`、`Exception`、`Error` 及部分派生类、[异常位置、代码、前序异常及栈](ERRORS.md) | 无完整原生异常类库，调用栈上限 32 层，省略参数 |
| 生成器 | 惰性 `yield`、带键产出、对数组或生成器的 `yield from`、`send`、`throw`、`rewind`、`current`、`key`、`next`、`valid`、`getReturn`、数组与实参展开 | 无按引用产出和自定义 `Traversable` 委托。关闭会关闭当前委托链，不支持多方同时驱动同一子生成器的全部语义 |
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
- `SORT_STRING` 和 `SORT_NATURAL` 可配合 `SORT_FLAG_CASE` 忽略 ASCII 大小写。多列排序支持 `SORT_ASC` 和 `SORT_DESC`。没有 `SORT_LOCALE_STRING`，需要区域排序时可由宿主提供比较器。

下面的数字排序保留了键和值的原始类型。字符串、整数和浮点数数值相等时按输入顺序排列。对应[测试向量](../testdata/php85.json)中的 `asort-ties-SORT_NUMERIC`。

```php
<?php
$a = ["a" => "10", "b" => 10, "c" => "10.0", "d" => "2", "e" => 2, "f" => 2.0];
asort($a, SORT_NUMERIC);
return array_keys($a); // ["d", "e", "f", "a", "b", "c"]
```

比较器应返回负整数、零或正整数。混合类型比较可能不满足传递性。对不一致或有副作用的比较器，不保证调用次数、顺序及最终结果与 PHP 一致。[排序实现](../sort.go) · [512 组双列排序对照](TESTING.md#reference) · [同分排名示例](../examples/embed/rank.php)

<a id="builtins"></a>

## 内建函数和常量

除上表的排序函数外，默认只提供下列辅助函数。除自动加载、字符串、JSON 和另有说明的接口外，均接收一个位置参数。[基础函数](../builtin.go) · [加载函数](../autoload.go)

| 用途 | 接口 |
| --- | --- |
| [自动加载](PROJECT.md) | `spl_autoload_register`、`spl_autoload_unregister`、`spl_autoload_functions`、`spl_autoload_call`、`spl_autoload` |
| 函数存在性 | `function_exists($function)` 查询当前 VM 的内建函数、Go 绑定和已声明 PHP 函数。名称忽略 ASCII 大小写，可带一个前导 `\`。不补当前命名空间，不触发类加载 |
| 类型存在性 | `class_exists`、`interface_exists`、`trait_exists`、`enum_exists`。可传第二参数 `autoload` |
| 数组长度 | `count($array)` |
| [字符串](TEXT_JSON.md) | `strlen`、`substr`、`strpos`、`str_contains`、`str_starts_with`、`str_ends_with`、`strtoupper`、`strtolower`、`mb_strlen`、`mb_substr` |
| [JSON](TEXT_JSON.md) | `json_encode`、`json_decode`、`json_validate`、`json_last_error`、`json_last_error_msg`、`JsonException`、`JsonSerializable`、编码和解码标志及 `JSON_ERROR_*` |
| 类型 | `gettype`、`get_debug_type`、`get_class`、`is_array`、`is_null`、`is_bool`、`is_int`、`is_float`、`is_string`、`is_numeric`、`is_object`、`is_callable` |
| 转换 | `intval`、`floatval`、`boolval`、`strval` |
| 集合 | `array_keys($array)`、`array_values($array)`、`array_is_list($array)`、`array_key_exists($key, $array)`、`in_array($value, $array, $strict = false)` |
| 常量 | 上述排序标志、`PHP_INT_MIN`、`PHP_INT_MAX`、`PHP_INT_SIZE`（8）、`PHP_FLOAT_MAX`、`PHP_EOL`（LF）、`INF`、`NAN` |
