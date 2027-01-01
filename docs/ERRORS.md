# PHP 异常与 Go 错误

[Go 接入](USAGE.md) · [运行限制](OPERATIONS.md#limits) · [兼容表](COMPATIBILITY.md) · [异常测试](../throwable_test.go)

## 在 Go 和 PHP 之间传递错误

在仓库根目录执行 `go run ./examples/errors`。[示例](../examples/errors/main.go)模拟报价服务不可用。Go 投递一个带私有原因的 `RuntimeException`，PHP 捕获后返回缓存价格 850，Go 仍能用 `errors.Is` 识别原始故障。

运行 `go run ./examples/errors -all` 可一次验证以下路径。[同步示例源码](../examples/errors/cases.go) · [输出断言](../examples/errors/main_test.go)

| 场景 | PHP 中的结果 | Go 中的判断 |
| --- | --- | --- |
| 报价期间异步投递 | `catch` 返回缓存价 850 | 用执行句柄投递。观察器收到 `Caught=true`，`LastError` 保留原始原因 |
| Go 回调返回 `php.Throw` | 捕获取得公开消息 `Unavailable` | `last.Code` 为 503，`errors.Is(last, cause)` 能识别私有原因 |
| JSON 格式错误且启用抛错 | 未捕获的 `JsonException` | `errors.Is(err, php.ErrorKind("JsonException"))` 判断类别，`errors.As` 读取 `payload.php` 第 2 行 |
| 数组求和遇到非法值 | 指定类别的警告升级为 `RuntimeException`，捕获后返回 `invalid` | `LastDiagnostics` 中 `Warnings` 和 `Promoted` 均为 1 |
| 步数耗尽或宿主强制中止 | `catch` 和 `finally` 都无法拦截 | 用 `errors.Is` 判断 `php.ErrLimit`、`php.ErrAborted` 和原始原因。外部资源由 Go 释放 |
| 单槽池连续处理两次除法 | 第一次捕获除零错误，第二次返回 25 | 第一次 `Report.LastError.Kind` 是 `DivisionByZeroError`，第二次 `LastError` 为 `nil` |

## 接口选择

| 需要做什么 | 选用的接口 | 生效时机 |
| --- | --- | --- |
| 从 Go 函数抛错 | `Bind` 或 `Register` 直接返回 `error`。没有错误返回值的回调可用 `c.Raise(err)` | Go 回调返回时 |
| 从另一个 goroutine 通知指定执行 | [`php.WithExecution`](REQUEST.md) 返回的 `target.InjectError(err)`，也可直接对独占 VM 调用 `vm.InjectError(err)` | 解释器到达检查点或本次执行退出时 |
| 先给 PHP 一个异常对象 | `vm.NewThrowable(ctx, err)`，再用 `SetValue` 或作为函数实参传入 | PHP 可以查看、保存、返回或 `throw` |
| 向暂停的生成器抛错 | `vm.ThrowInto(ctx, gen, err)` | 当前 `yield` 处。直接委托子生成器时转发给子生成器，委托迭代器或数组时由外层处理。返回值与 `Next` 一致 |
| 读取脚本返回的异常对象 | `vm.ThrowableError(v)` | 立即返回 `(*php.Error, error)`，不执行脚本 |
| 获取本次执行的结果和诊断 | 先检查执行返回的 `err`，再按需取 `vm.LastError()` 或 `pool.Report.LastError` | 本次执行结束后 |
| 观察多次捕获或最终失败 | `php.WithErrorObserver(fn)` 或 `pool.Config.OnError` | 匹配 `catch` 时和未处理的错误离开 VM 时同步通知 |

## 选择投递时机

**回调内**　`c.Raise` 只登记一次错误，随后应尽快从回调返回。它不会中断 Go 代码。若同时返回非空错误，显式返回值优先，强制停止优先于两者。每个嵌套回调各有独立的待抛错误。`*php.Call` 只能由当前同步回调使用。回调内转换对象用 `c.NewThrowable(err)` 和 `c.ThrowableError(v)`。

**运行中**　复用 VM 或池时推荐[单次执行句柄](REQUEST.md)。直接操作 VM 时，`vm.InjectError` 是唯一允许与执行并发的 VM 方法。每次只允许一条待投递错误。返回 `nil` 表示已接收，PHP 是否捕获取决于抵达检查点时所在的代码。解释器会在成功的宿主回调或输出返回后、部分循环回跳、周期检查和受保护代码段正常退出时处理投递。不能抢占阻塞的 Go 代码。[部分循环](OPTIMIZER.md#取消和异常投递)在批次边界也处理投递。没有经过可投递位置时，错误可能到执行退出才返回。

- 空闲、重置、快速标量调用或收尾阶段可能返回 `php.ErrNotRunning`。已有待投递错误返回 `php.ErrErrorPending`。传入 `nil` 返回 `php.ErrNilError`。`Raise` 也拒绝重复登记和空错误。
- 错过最后一个可捕获位置时，错误会从 Go 执行入口返回。退出时已有未处理的错误优先于待投递的普通错误。进入异常处理器前若已有强制中止请求，直接终止，Go 可通过错误链读取两种原因。队列不会跨执行保留。
- `vm.InjectError` 以调用时正在执行的 VM 为目标。直接使用它时，复用 VM 前应等投递者退出。池内不要保存 VM 指针。`target.InjectError` 绑定指定执行，结束后不会投递给下一次调用。

**执行前**　下面的函数把业务异常作为值交给脚本，由脚本决定何时抛出。异常对象只属于创建它的会话。错误值类型不符、跨 VM 或重置后再读会报告 `TypeError`。强制停止无法转成可捕获的对象。`ThrowInto` 只接受已经产出且尚未结束的生成器。

```go
func roundTrip(ctx context.Context, vm *php.VM, cause error) (*php.Error, error) {
    v, err := vm.NewThrowable(ctx, php.Throw("RuntimeException", "报价不可用", 503, cause))
    if err != nil {
        return nil, err
    }
    if err = vm.SetValue("issue", v); err != nil {
        return nil, err
    }
    result, err := vm.Eval(ctx, `try { throw $issue; } catch (Throwable $e) { return $e; }`)
    if err != nil {
        return nil, err
    }
    return vm.ThrowableError(result)
}
```

## 从 Go 获取错误

**执行结果以返回的 `err` 为准。** `last, readErr := vm.LastError()` 中的 `readErr` 表示读取是否成功。VM 忙时返回 `php.ErrBusy`。执行失败时 `last` 是最终错误，成功时是最后一次匹配 `catch` 的异常，没有捕获则为 `nil`。请在下一次顶层执行前读取。`NewThrowable`、`Next` 等操作也会更新记录。`Reset` 和 `ResetForReuse` 清空记录。参数预检、独立编译、`ThrowableError` 和配置接口不更新记录。池会在重置前复制记录，排队、输入校验、结果读取等错误仍应检查 `Pool.Run` 的返回值。

`func(ctx context.Context, event php.ErrorEvent)` 可从 `ctx` 提取请求标识。`event.Caught` 为真表示处理器已匹配，`event.Error` 保存当时的快照。重抛可能产生多条事件。被 `finally` 的返回值覆盖且没进入 `catch` 的异常没有事件。`vm.Eval` 的入口语法错误会报告最终失败，独立 `php.Compile` 的错误由调用方直接处理。普通警告由[诊断配置](DIAGNOSTICS.md)单独处理。升级为异常后适用同一捕获规则。错误观察器不接收池排队错误和执行前的预算拒绝。

观察器应立即返回，不重入 VM 或池，不保存上下文。多个池槽位可同时调用它。捕获事件的快照会消耗分配预算，观察器 panic 会停止执行并保留原错误，返回的错误同时匹配 `php.ErrHostPanic` 和 `php.ErrAborted`。不开启观察器时，只为最后一次捕获或最终失败保留诊断快照。

## 捕获范围和强制停止

普通 Go 回调、虚拟文件读取和输出错误现在可被 PHP 捕获。脚本处理后正常返回时，Go 收到的执行错误是 `nil`。原先靠返回普通 `error` 强制终止脚本的回调，改为返回 `php.Abort(err)`。授权失败、事务失败等必须由宿主决定的结果也应在 Go 端检查。

| 来源 | PHP 行为 | Go 端判断 |
| --- | --- | --- |
| [JSON 函数](TEXT_JSON.md) 指定 `JSON_THROW_ON_ERROR`，且未启用部分编码输出 | 处理失败抛 `JsonException`，错误码对应 `JSON_ERROR_*` | `errors.Is(err, php.ErrorKind("JsonException"))`，从 `*php.Error` 读取 `Code` |
| `Bind`、`Register`、[`RunSession`](SESSION.md) 回调返回普通错误，或运行时虚拟文件读取失败 | `HostError` 继承 `RuntimeException`，消息已脱敏 | `errors.Is(err, cause)` |
| `io.Writer` 返回错误或短写 | `OutputError` 继承 `RuntimeException`，消息已脱敏 | 原始错误或 `io.ErrShortWrite` |
| 通过上述接口传入 `php.Throw(kind, message, code, cause)` | 抛出指定内建异常，消息和整数代码对脚本可见 | `errors.Is(err, php.ErrorKind(kind))`，原始 `cause` 保留 |
| `include` 或 `require` 运行时编译失败 | 语法错误抛出 `ParseError`，继承 `CompileError` 和 `Error` | `errors.Is(err, php.ErrorKind("ParseError"))` |
| `include`、`include_once` 找不到文件 | 返回 `false`。同一情形下 `require` 和 `require_once` 抛出 `Error` | 缺失与权限、读写错误分开处理 |
| `php.Abort(cause)` | 强制停止，跳过 PHP 的 `catch` 和 `finally` | `errors.Is(err, php.ErrAborted)`。`Abort(nil)` 也会停止 |
| 宿主回调、文件系统、输出对象发生 panic | 强制停止 | 同时匹配 `php.ErrHostPanic` 和 `php.ErrAborted` |
| 宿主错误链存在循环或超过检查上限 | 强制停止 | 同时匹配 `php.ErrInvalidHostError` 和 `php.ErrAborted` |
| 取消、超时、资源超限、解释器内部故障 | 强制停止 | `context.Canceled`、`context.DeadlineExceeded`、`php.ErrLimit` 或 `InternalError` |

[池](WEB.md#pool)的 `Bind`、`read` 和 [`Probe.Check`](DEPLOY.md) 在 PHP 执行之外运行。发生 panic 时检查相应 Go 接口返回的 `error`，同样匹配 `php.ErrHostPanic` 和 `php.ErrAborted`。

普通异常在函数和生成器中均可捕获。`finally` 抛出的新异常会替换待传播的异常，原异常保留在 `getPrevious()` 链中。Go 调用 `Compile`、`CompileFile` 或 `Eval` 时，入口源码的语法错误发生在执行之前，脚本无法捕获。

## 显式公开业务错误

`php.Throw` 可以作为回调错误返回，也可以传给 `Raise`、`InjectError`、`NewThrowable` 或 `ThrowInto`。`kind` 采用内建可抛类型的规范名称，区分大小写，如 `InvalidArgumentException`。类型无效或 `message` 超过 4,096 字节时，降级为脱敏的 `HostError`。强制停止、取消和超限优先。消息中不要拼接数据库错误、凭据或宿主路径。

下面的 Go 函数使用 `errors` 和 `php "github.com/AliceSync/go-php"`。

```go
var errQuantity = errors.New("quantity below minimum")

func bindQuantity(vm *php.VM) error {
	return vm.Bind("check_quantity", func(n int64) error {
		if n < 1 {
			return php.Throw("InvalidArgumentException", "数量至少为 1", 1001, errQuantity)
		}
		return nil
	})
}
```

在同一个 VM 内执行以下脚本。第三个构造参数保存原异常对象。

```php
<?php
try {
    check_quantity(0);
} catch (InvalidArgumentException $e) {
    throw new RuntimeException("订单无效", 2001, $e);
}
```

Go 收到的外层 `*php.Error` 的 `Kind` 为 `RuntimeException`，`Code` 为 `2001`，`Previous.Code` 为 `1001`。`errors.Is(err, errQuantity)` 仍为真。原样重抛可用 `throw $e`。在同一次 Go 回调内，直接返回 `Call.Invoke`、`Call.Call` 或 `Call.CallMethod` 的异常，或用 `fmt.Errorf("…: %w", err)` 包装后返回，都能保留 PHP 异常对象身份。

Go 端可使用 [`errors.Is` 和 `errors.As`](https://pkg.go.dev/errors) 区分中止、错误链中的原因与最外层的类型。以下代码假定 `err` 是本次执行返回的错误。

```go
var pe *php.Error
var limit *php.LimitError
switch {
case errors.Is(err, php.ErrHostPanic):
    // 宿主 panic
case errors.Is(err, php.ErrAborted):
    // 其他强制停止
case errors.As(err, &limit):
    fmt.Printf("kind=%s limit=%d used=%d requested=%d request=%t\n",
        string(limit.Kind), limit.Limit, limit.Used, limit.Requested, limit.Request)
case errors.Is(err, php.ErrLimit):
    // 没有结构化明细的固定上限
case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
    // 取消或超时
case errors.As(err, &pe):
    fmt.Printf("%s %s:%d code=%d\n", pe.Kind, pe.File, pe.Line, pe.Code)
case err != nil:
    // 配置、并发使用等 Go 接口错误
}
```

`WithFS` 因执行额度拒绝动态文件时，即使 `Stat` 已报告大小、尚未读取正文，也能匹配 `php.LimitSteps` 或 `php.LimitMemory` 并取得 `*php.LimitError`。固定的单文件、会话源码量和文件数上限继续用 `php.ErrLimit` 判断。详见[动态文件计费](OPERATIONS.md#fs-limits)。

## 宿主错误链

解释器、池回调、`CompileFS`、`CompileProject` 和 `Disassemble` 对宿主错误链的遍历上限是 256 层、1,024 个节点。循环或超限时返回匹配 `php.ErrInvalidHostError` 和 `php.ErrAborted` 的错误。VM 在分类时遇到宿主 `Unwrap`、`Is` 或 `As` 抛出 panic，会按宿主 panic 停止。panic 携带的错误在 Go 查询时才展开，无法安全展开的原因以 `php.ErrInvalidHostError` 代替。

回调执行 `panic(cause)` 后，另一个回调可以用 `return err` 或 `panic(err)` 转交 VM 返回的 `err`。只要错误链有效且未超限，两个错误都能匹配原始原因、`php.ErrHostPanic` 和 `php.ErrAborted`。先查哪一个、重置 VM 或跨 VM 转交都不影响结果。

嵌套的 panic 共享已展开的链，同一路径上的 `Unwrap` 只调用一次。构建新的错误链时，重复分支仍按出现次数计入节点上限。分别抛出同一个原始错误，或直接把它放在不同分支里，仍可能多次调用其方法。[转交与并发测试](../host_replay_test.go)

用 `errors.Is` 和 `errors.As` 查询原因。含自定义匹配或包装方法的错误可能使用代理，不能依赖 `Cause == 原错误` 或逐层 `errors.Unwrap`。返回 Go 后查询时，某个自定义匹配方法发生 panic 只视为该节点未匹配，仍检查其余节点。宿主方法需要及时返回，且应能安全地被并发查询。[VM 测试](../host_boundary_test.go) · [池测试](../pool/boundary_test.go)

## 诊断边界

- `errors.As(err, &pe)` 需要先声明 `var pe *php.Error`。`pe.Catchable()` 描述该错误在执行期间能否被 PHP 捕获。仅看 `Kind` 无法区分普通 `HostError` 与回调 panic。
- `errors.Is(err, php.ErrorKind("TypeError"))` 按规范名称精确匹配错误链，不匹配父类。只判断最外层时读取 `pe.Kind`。`pe.Cause` 保存 Go 原因，`pe.Previous` 保存 PHP 上一个异常。
- [PHP Throwable 接口](https://www.php.net/manual/en/class.throwable.php)在本项目中支持 `getMessage()`、`getCode()`、`getFile()`、`getLine()`、`getPrevious()`、`getTrace()`、`getTraceAsString()` 和 `__toString()`。显式创建的异常记录构造位置，重抛保留该位置。Go 的 `File`、`Line` 与之对应，`Column` 通常仅在语法错误时有值。
- 调用栈最多记录 32 个 PHP 调用点，省略实参、接收对象和 Go 栈。Go 的 `Trace` 元素包含 `File`、`Line`、`Function`、`Class` 和 `Type`。传给 Go 的错误快照最多保留 64 层 `Previous`，不携带 VM 对象句柄。
- 默认字符串形式按顺序列出前序异常、公开消息、脚本位置和 PHP 调用栈，不拼接 Go 的 `Cause`。实现 `__toString()` 的子类可调用 `parent::__toString()`。转换和拼接也消耗内存与步数。传给外部用户前仍要过滤脚本路径和业务数据。
- 快照会复制调用栈及前序异常。错误链中的原始 Go 错误仍按引用保留，要求宿主避免并发修改。默认 JSON 编码跳过 `Cause`、`ErrorEvent.Error` 和 `pool.Report.LastError`。消息、路径和栈仍可能含敏感数据，只记录经过筛选的字段。
- 强制停止不会回滚已写入的数据或外部操作。宿主资源用 Go 的 `defer` 释放，回调和文件系统配合上下文取消。
