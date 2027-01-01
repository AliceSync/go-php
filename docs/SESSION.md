# Go 在同一次执行中调用 PHP

入口返回对象、闭包或生成器，Go 需要接着操作它时，用 `RunSession`。入口直接返回最终数据时，用 [`Pool.Run`](WEB.md#pool)。两种池调用成功时都会重置 VM，执行失败时丢弃该 VM。

## 运行示例

```sh
go run ./examples/session
```

[Go 主程序](../examples/session/main.go)预编译三个 [PHP 文件](../examples/session/rules/)，创建两个槽位，在每个槽位试算同一笔订单后发布。正式请求的流程如下。

1. PHP 入口从 `$input` 读取会员等级，返回 `Billing\Ledger`。
2. Go 逐项调用 `c.NewObject` 和 `c.CallMethod`。PHP 校验数量，调用 Go 的 `unit_price` 并按商品合并金额。
3. Go 通过 `c.Next` 读取发票行，检查生成器的 `getReturn()` 是否等于行金额之和。只把商品编码和整数金额带出回调。

```text
BOOK 3675
PEN 210
total 3885 cents
```

## 选择入口

| 调用 | 返回值 | 生命周期 |
| --- | --- | --- |
| `vm.RunSession(ctx, program, fn)` | `error` | 执行编译好的程序。VM 状态保留，独立请求之间由调用方重置 |
| `vm.RunFileSession(ctx, name, fn)` | `error` | 按 [`RunFile` 规则](PROJECT.md) 加载入口。VM 状态保留 |
| `p.RunSession(ctx, input, fn)` | `pool.Report, error` | 输入写入 `$input`。成功重置，已开始处理的请求失败时丢弃 VM |
| `live.RunSession(ctx, input, fn)` | `pool.Version, pool.Report, error` | 在排队前固定已发布版本，换版不影响本次调用 |

`fn` 的类型为 `func(*php.Call, php.Value) error`。传入 `nil` 返回 `php.ErrNilSession`。入口失败不会调用 `fn`。下例的入口应返回具有 `total(): int` 方法的对象。

```go
func total(ctx context.Context, p *pool.Pool, input php.Value) (int64, error) {
    var cents int64
    _, err := p.RunSession(ctx, input, func(c *php.Call, order php.Value) error {
        v, err := c.CallMethod(order, "total")
        if err != nil {
            return err
        }
        if v.Kind() != php.KindInt {
            return errors.New("expected an integer amount")
        }
        cents = v.Int()
        return nil
    })
    if err != nil {
        return 0, err
    }
    return cents, nil
}
```

## 有效期与预算

- 回调与入口共享同一个 [`Request` 计数、`Execution` 句柄](REQUEST.md)、步骤、深度、时间、分配与输出预算。会话回调计一次原生调用。`Report.Execution` 包含入口和回调，`Report.Wait` 记录排队时间，重置时间不包含在这两项内。`Execution.Done()` 在回调退出、VM 释放执行权后关闭，此时池可能还在重置。
- 仅在回调的当前 goroutine 同步使用 `*php.Call`。不复制、保存或交给其他 goroutine。通过 `c.Call` 等进入嵌套调用时，外层句柄暂停，返回后恢复。回调结束即失效。失效时 `Context()` 返回 `nil`，`Get` 报未找到，返回错误的方法返回 `php.ErrCallExpired`。
- 不要在回调内再向同一个池排队，也不要直接调用正在执行的 VM。对外部 I/O 传递 `c.Context()`，自行设置超时、处理取消。VM 无法强行中断任意 Go 代码。
- 在回调内复制所需结果，等最外层调用返回成功后再使用。池重置会使 PHP 对象、闭包、生成器和引用失效。发生故障时，已经写入外部系统的数据不会回滚。

| 回调要做的事 | `*php.Call` 方法 |
| --- | --- |
| 调用函数、闭包、方法或批量处理整数 | `Call`、`Invoke`、`CallMethod`、`MapInts` |
| 创建对象、读写属性、读写全局变量 | `NewObject`、`GetProperty`、`SetProperty`、`Get`、`Set` |
| 加载模块、控制生成器 | `RequireOnce`、`Next`、`ThrowInto`、`CloseGenerator` |
| 按本次预算转换 Go 值 | [`FromGo`](USAGE.md#values) |
| 查看本次上限与当前用量，为宿主操作计费 | [`Limits`、`Stats`、`Charge`](OPERATIONS.md#host) |
| 创建或读取异常，退出时抛错 | `NewThrowable`、`ThrowableError`、`Raise` |

这些方法也适用于 `Register` 回调。`SetArg` 需要可写 PHP 实参，会话回调没有这种实参。提前结束遍历需显式关闭生成器，强制停止可能跳过 PHP 的 `finally`。宿主资源由 Go 负责释放。

## 失败和预热

会话回调沿用 [Go 错误接口](ERRORS.md)。返回嵌套调用给出的原始错误可保留 PHP 栈。普通 Go 错误包装为 `HostError`，用 `errors.Is` 追踪原因。用 `php.Throw` 显式指定可公开的异常信息。会话回调 panic、取消和预算耗尽均使本次执行失败。入口已返回，入口中的 `try` 无法捕获后续回调错误。

[发布探针](DEPLOY.md)的 `pool.Probe.Check` 和 `Session` 必须二选一。`Check` 和 `Pool.Run` 的 `read` 在执行结束后读取结果，`Session` 在执行内运行。三者发生 panic 时都返回同时匹配 `php.ErrHostPanic` 和 `php.ErrAborted` 的错误。增加 `Session` 字段后，旧式按位置构造的 `Probe` 需要改为带字段名的写法。

[分次调用与会话对照](EMBEDDING_BENCH.md#sessions) · [会话测试](../session_test.go) · [池重置与版本固定测试](../pool/session_test.go) · [完整示例测试](../examples/session/main_test.go)
