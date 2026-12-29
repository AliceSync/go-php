# 架构设计

go-php 用 Go 实现词法分析、语法解析、寄存器指令编译和解释执行。编译结果只保存代码与元数据，宿主把运行状态交给各自的 VM。运行时不启动 PHP 进程，也不加载 Zend 或本机机器码。

```text
PHP source → lexer → parser → compiler ──┐
                                         ├─→ Program / Modules ─┬─→ VM A → Go A
GPHS → decrypt → GPHO → read + verify ───┘                      └─→ VM B → Go B
```

图中的 GPHS 路径表示默认加密指令包。自定义 [GPHA](CUSTOM_SEAL.md) 按密钥 ID 选择认证解密实现，认证后进入同一 GPHO 校验流程。模块集可选用 [`Prepare`](PROJECT.md) 构建跨文件类型索引和预链接描述。加密源码由 `OpenSource` 还原后走源码编译路径。

## 状态归属

| 生命周期 | 所有者 | 主要内容 | 共享规则 |
| --- | --- | --- | --- |
| 编译或加载后 | `*Program`、`*Modules`、`*Project` | 指令、函数原型、类描述、优化候选、逻辑路径 | 只读，可供多个 VM 并发使用 |
| 会话 | `*VM` | 全局变量、函数表、类、静态属性、枚举实例、SPL 队列、已加载路径、动态文件缓存、帧缓存、Go 绑定 | 单执行流独占。`Reset` 清除 PHP 状态并更换对象身份标识 |
| 请求 | [`*Request`](REQUEST.md) | 共享截止时间与累计计量 | 一次只允许一个顶层执行占用。可跨 VM 顺序使用 |
| 执行句柄 | `*Execution` | 独立投递标识、启动与结束信号 | 只对应一次实际进入 VM 的调用，允许跨 goroutine 投递 |
| 顶层调用 | `run` | 上下文、剩余步数、深度、分配与输出计量、当前回调 | 嵌套 PHP 调用、模块加载和 Go 回调共享。退出时更新 `LastStats` 和 `LastError` |
| 函数调用 | `frame` | 程序计数器、变量槽、临时值、作用域、引用目标 | 普通帧返回后清空，按调用深度复用。生成器有独立帧 |
| 生成器挂起期间 | `generator` | 执行位置、局部变量、当前键值、委托和异常处理区间 | 属于创建它的 VM，下一次恢复时使用当次调用的预算 |

首个全局变量的绑定直接存放在 VM 中，其他全局变量按需建表。引用单元单独分配，避免闭包等对象仅因持有一个引用就保留整个 VM。`Reset` 同时清空两处绑定。[实现](../vm.go) · [加载、重绑定与重置测试](../global_table_test.go)

宿主注册的闭包、`io.Writer`、数据库连接等由 Go 应用持有。多个 VM 共用这些对象时，宿主负责同步和访问控制。`Reset` 保留绑定、模块集、输出和限制，不能替换模块集或清理闭包捕获的数据。

<a id="pool"></a>

## 请求与虚拟机池

[`pool.Pool`](../pool/pool.go)持有一个只读程序或文件入口、可选模块集或项目、文件系统配置和固定数量的槽位。空闲槽位通过带缓冲的通道移交，第二个通道限制等待者数量。当前请求的 goroutine 通过 `VM.SetValue` 同步写入 `$input`、执行程序、读取统计并校验结果。池不启动后台工作协程，调用方在接收新请求前完成配置和绑定。

成功时，`ResetForReuse` 更换会话身份并清空 PHP 状态。可保留的存储有明确上限。

- 普通帧仅保留前八层，每帧至多 256 个值槽，合计至多 1,024 个。相邻请求深度不同时，未用到的已清空帧也计入这个上限。栈指针切片的容量至多为 8。
- 生成器只保留至多两个已执行结束或关闭、完全分离并清空的帧，每个至多 32 个值槽。挂起帧不参与复用。
- 全局变量溢出表、已引入模块表、函数表、常量表、静态局部变量表、类表和枚举状态表在各自至多 16 项时可以清空复用。使用 `WithProject` 时，已引入模块表和类表的复用上限分别为 1,024 项。发生过类型链接或枚举初始化回滚时，直接丢弃类表和枚举状态表。

下次首次使用按新帧及所需槽数重新计费，旧容量不能绕过内存限制。启用 `DiscardBuffers` 时改用 `Reset`。两种方式都会丢弃挂起的生成器，不能依靠重置触发 `finally`。[冷启动计费与旧句柄测试](../reuse_test.go)

失败时只归还槽位，下一位调用者重建 VM 和绑定。`Report.Slot` 是槽位编号，重建后仍沿用。池化不会撤销 Go 回调的外部写入。[Web 示例与故障处理](WEB.md)

## 编译、加载与执行

1. [词法器](../lexer.go)处理 PHP 标签、模板、字符串和数字。[语句解析](../parser.go)、[表达式解析](../expression.go)与[名称解析](../namespace.go)生成语法结构。
2. [编译器](../program.go)把局部变量映射为槽位，分别编译[表达式](../compile_expr.go)和[控制流](../compile_stmt.go)。一般顶层声明与入口指令分开保存。可执行语句之后带依赖的类型使用 `DECLARE_TYPE` 在语句位置链接。条件声明在对应指令执行时注册。
3. 可用 `MarshalBinary` 把基线指令写为 GPHO，或用 `Seal` 加密。加载时[读取结构](../opcode_read.go)并[校验操作数和跳转](../opcode_verify.go)。明文包仅用于可信缓存。持久化格式不保存会话、密钥或宿主函数。见[格式与发布](OPCODE.md)。
4. [优化器](../optimize.go)在编译或加载时分析指令。执行前再核对类型、溢出、引用及预算条件，条件不符时执行原指令。闭包捕获槽、`$this` 的位置及实参寄存器能否连续读取也在此时确定。优化计划不写入指令包。`WithOptimizations(false)` 可建立[基线对照](OPTIMIZER.md)。
5. [VM](../vm.go)在 `Run` 或模块加载时检查函数重名并解析类依赖，再运行入口。[解释循环](../execute.go)按当前 PC 取指，读取或更新槽位，通过[调用分派](../call.go)进入 PHP 函数、方法、[内建操作](../builtin.go)或 [Go 绑定](../native.go)。

例如 [`sum10000`](../testdata/workloads.php) 的循环在 [PC 5](INSTRUCTIONS.md) 比较边界。优化器能证明整数范围、步数和别名满足要求时，把连续累加合并为等差求和。遇到可能溢出的数据则保留逐步执行，以便在正确位置转成浮点。这个优化解释了该项与[常规脚本耗时](TIMINGS.md)的差距。

## 值、数组与对象

[`Value`](../value.go)保存类型标记、标量和可选数据。普通变量按值传递。[写入路径](../place.go)处理变量、下标、属性和别名。引用指向共享单元。对象、闭包和生成器携带所属 VM 的标识，跨 VM 或重置后不能再使用。

[数组](../array.go)用 `items []Pair` 保存遍历顺序，索引只负责定位。键按顺序为 `0..n-1` 时直接寻址。对其他键序，8 项以内线性查找，超过 8 项按键的类型和范围选择小整数位置表或散列表。覆盖只改值，删除会压紧条目，新键写到末尾。`next` 单独记录[下一个追加键](ARRAYS.md#append)，删除不会重算它。

大型索引与删除历史按需另行分配。linux/amd64 上，数组头由 80 字节减至 64 字节，需要散列表的数组会多分配一个辅助结构。数组共享后只在写入时分离修改的路径，嵌套对象仍保持身份。最多 8 项的初始条目可以和数组头一起分配，扩容后清除旧槽中的指针。[存储与索引测试](../array_layout_test.go)

按引用遍历会把当前元素绑定到变量。变量移到下一项、解除绑定或离开局部作用域后，临时绑定不应让今后分离的数组副本继续共享该元素。显式别名与引用捕获需要保留共享单元。遇到删除时才分配插入序号表，让嵌套遍历和挂起的生成器分别按序号恢复。[引用与迭代测试](../iteration_test.go)

[宿主输入检查](../vm.go)为已经共享且只含标量和纯数组的树保存最大子数组宽度与嵌套深度。摘要用原子操作发布，后续传入时重新核对接收方限制。遇到引用、活动的引用遍历、对象、闭包或环时，不给相应祖先建立摘要。摘要不包含 VM、字段地址或宿主数据。

[比较](../operators.go)按值类型选择数值或字符串规则。[排序](../sort.go)按模式选择整数排序、稳定排序或保留原序号的比较路径。脚本比较器与外层调用共用预算。排序完成后才写回目标。重编键或保留键由[具体函数](COMPATIBILITY.md#sort)决定。

[类与继承](../class.go)、[接口和 trait](../compose.go)、[属性](../properties.go)通常在 VM 中链接。依赖闭合且不带普通常量、属性初值或静态属性的小型声明组可以包含枚举，在编译或加载时[预链接](../optimize_classes.go)。VM 只共享只读描述，仍独立登记类型、保存实例和函数静态变量。[对象](../object.go)按插入顺序保存属性槽，超过 4 项时可建索引，属性单元地址不随扩容改变。类常量和属性初值按需计算。[枚举](../enum.go)按会话延迟求值，验证类型及重复值后才发布单例。最多 8 项时顺序查找，首次调用 `cases()` 才构造列表。更大的枚举在初始化时生成列表，带值枚举同时建立反向索引。[跨 VM 与预算测试](../enum_session_test.go)

<a id="modules"></a>

## 虚拟模块与作用域

[`CompileModules`](../modules.go)接收逻辑路径到源码的映射。`CompileFS` 只在编译时读取显式列出的文件，之后不保留文件系统。磁盘文件的权限和符号链接由宿主控制。`WithFS` 可另授予运行期读取权限。相同路径的静态模块优先。运行时不自行查找工作目录、`include_path` 或 URL。[项目索引、加载顺序及预链接](PROJECT.md)

| 请求 | 解析方式 |
| --- | --- |
| 登记模块、`RunFile` 入口 | 虚拟根下的规范相对路径，如 `rules/main.php` |
| 从 `rules/main.php` 引入 `./tax.php` | 只查 `rules/tax.php` |
| 从 `rules/main.php` 引入 `../tax.php` | 只查根下的 `tax.php`，禁止越出虚拟根 |
| 从 `rules/main.php` 引入 `tax.php` | 先查根下的 `tax.php`，找不到时查 `rules/tax.php` |
| 空名、非法 UTF-8、绝对路径、反斜线、冒号、NUL、超过 4,096 字节 | 拒绝 |

编译和指令包加载均校验模块路径。精确命中登记名时直接使用已验证的程序，其余路径仍执行相对路径解析和边界检查。`include`、`require` 和 `RunFile` 每次执行。`include_once` 和 `require_once` 在规范路径已登记时直接返回 `true`。链接成功后、正文执行前写入登记表，因此循环的 `require_once` 能停止，正文抛错也会留下记录。普通引入借用调用者的局部变量与 `$this`，函数和类声明留在 VM 内。[模块测试](../modules_test.go)

## 挂起、回调与取消

[生成器](../generator.go)在 `yield` 处保存帧，暂停时解除与当前 `run` 的关联，不为每个生成器启动 goroutine。`yield from` 委托给数组或子生成器。完整消费或显式 `CloseGenerator` 可以执行待处理的 `finally`。关闭尚未启动的生成器不会执行其正文。已结束的生成器保留身份、结束状态和返回结果，与可回收的执行帧分离。

普通 PHP 函数、方法和闭包间的显式 `throw` 通过返回路径传递异常对象及源位置。`catch` 按类型匹配，`finally` 仍可覆盖待处理的返回或异常。生成器在自己的挂起帧中处理异常。内部操作、宿主入口与超限仍可通过 Go 栈展开退出。[异常传播测试](../throw_test.go)

[错误投递](../error_bridge.go)通过同一个原子指针区分空闲、独占操作、可接收错误和已有一条待处理错误。投递者只交换指针，执行者在检查点把 Go 错误转换为 PHP 异常。退出与投递同时发生时，由原子操作的先后决定本次执行是否接收该错误。执行状态在释放 VM 之前清空。同步的 `Call.Raise` 另存于当前回调，避免影响嵌套调用。

匹配 `catch` 时记下最近的异常。配置观察器后，每次匹配还会生成含调用栈和前序异常的快照。最终诊断可在执行后读取，池在重置前取出本次快照。[转换与生命周期](ERRORS.md)

Go 回调用当前 `*php.Call` 同步重入。VM 暂停外层回调令牌，内层调用结束后恢复。退出回调后令牌失效。[回调测试](../native_loop_test.go)

执行入口固定调用方和 VM 限时中较早的截止时间。解释器直接检查绝对时间，`Eval` 编译或回调读取 `Call.Context()` 时才按需创建带期限的上下文。同步重入不续期。[截止时间测试](../timeout_test.go)

计费跨过 256 步边界及部分耗时操作前后会检查取消。普通 PHP 异常进入脚本的处理区间。普通 Go 回调、动态文件读取和输出错误可捕获。[超限、取消、显式中止、宿主 panic 和内部故障](ERRORS.md)直接终止调用。失败时先前的状态和副作用保留。内存计费不覆盖全部 Go 堆，取消不能抢占阻塞的宿主操作。见[运行配额](OPERATIONS.md#limits)及[安全边界](../SECURITY.md)。

## 运行时扩展

[请求计量](../request.go)在进入解释器前取得请求使用权，把单次限制收紧到剩余额度。退出时累加实际计量并恢复原限制。绑定单次执行时，投递必须匹配此次调用独有的标识。在返回后保留旧句柄不会获得下一次执行的投递权。

[自适应缓存](OPTIMIZER.md#adaptive)只存放在当前 VM。共享的编译结果、明文字节码和加密包不携带运行时命中记录。启用[诊断](DIAGNOSTICS.md)、[调试或分析](INSPECT.md)后，进入同一解释器的基础执行路径。执行指令前先检查断点，再检查读取诊断。分析器在帧退出及生成器挂起时累计样本。

[部署控制](DEPLOY.md)在私有池中逐槽预热并验证候选入口，通过原子指针同时发布池和版本标识。每次调用在排队前固定版本。发布与回滚不会迁移已经开始的请求。

## 实现参考

- PHP 手册中的[数组](https://www.php.net/manual/en/language.types.array.php)、[数字字符串](https://www.php.net/manual/en/language.types.numeric-strings.php)、[比较](https://www.php.net/manual/en/language.operators.comparison.php)、[运算符优先级](https://www.php.net/manual/en/language.operators.precedence.php)和[排序](https://www.php.net/manual/en/array.sorting.php)。
- PHP 手册中的[引入作用域](https://www.php.net/manual/en/function.include.php)、[require_once](https://www.php.net/manual/en/function.require-once.php)、[生成器](https://www.php.net/manual/en/language.generators.syntax.php)、[Generator 方法](https://www.php.net/manual/en/class.generator.php)与[枚举](https://www.php.net/manual/en/language.enumerations.basics.php)。
- 非传递比较和自然序的行为参考了 PHP 项目的 [Zend 排序](https://github.com/php/php-src/blob/PHP-8.5/Zend/zend_sort.c)与[自然序比较](https://github.com/php/php-src/blob/PHP-8.5/ext/standard/strnatcmp.c)。本项目用 Go 实现，测试对照见[固定用例](../testdata/php85.json)。
