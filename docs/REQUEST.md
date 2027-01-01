# 请求预算与单次执行句柄

[单次限制](OPERATIONS.md#limits) · [错误传递](ERRORS.md) · [多版本池示例](../examples/runtime/main.go) · [异步投递示例](../examples/errors/main.go)

| 目标 | 用法 | 有效范围 |
| --- | --- | --- |
| 设置 VM 每次执行的上限 | [`php.WithLimits`](OPERATIONS.md#limits) | 由 VM 配置决定，包括顶层执行及内部 PHP 和 Go 回调 |
| 收紧单次执行上限 | `php.WithRunLimits` | 使用返回的上下文进入 VM 或池时，每次单独计量 |
| 限制一串调用 | `php.NewRequest` | 使用同一请求上下文的顺序执行，可以跨 VM 或池 |
| 向一次执行投递错误 | `php.WithExecution` | 第一次实际进入 VM 的执行。退出后句柄失效 |
| 取消整个请求 | `req.Close()` 或取消父上下文 | 当前及后续使用此请求的调用。取消不能抢占阻塞的 Go 代码 |

## 收紧单次上限

`ctx, err := php.WithRunLimits(ctx, php.Limits{MaxSteps: 50_000, Timeout: 20 * time.Millisecond})`。检查错误后，将 `ctx` 传给 `vm.Run`、`p.RunSession` 等入口。负值返回 `php.ErrInvalidLimits`，零值保留原限制。多次叠加时逐项取最严限制，不能提高 VM 上限或补充请求余额。复用上下文时，每次重新计算单次预算。

`Timeout` 从进入 VM 起算。需要覆盖池排队时，使用带截止时间的父上下文或 `php.NewRequest`。

当 `MaxArray` 低于 VM 的配置时，解释器在执行脚本前检查全局变量、常量、类字段、静态变量和已注册的自动加载器，包括经引用、对象、闭包、生成器和迭代器保留的数组。即使脚本不读取某个变量，保留的超宽数组也会导致本次执行失败。仅由 Go 持有的句柄在传回 VM 时检查。枚举的 `cases()` 在返回缓存数组前也会检查宽度。

检查会消耗本次执行的步数及逻辑分配预算。遇到超宽数组时返回匹配 `php.LimitArray` 的错误，原数组不会被截断。若先耗尽步数或分配预算，则返回对应的限额错误。常驻会话可先用原限制清理数据，或重置后再加载。池会丢弃失败的 VM。[回归测试](../run_arrays_test.go)

## 跨调用计量

```go
func apply(ctx context.Context, vm *php.VM, p *php.Program) (php.Value, error) {
    req, err := php.NewRequest(ctx, php.RequestLimits{
        MaxSteps:      500_000,
        MaxMemory:     8 << 20,
        MaxOutput:     64 << 10,
        MaxExecutions: 2,
        Timeout:       250 * time.Millisecond,
    })
    if err != nil {
        return php.Null(), err
    }
    defer req.Close()
    if _, err = vm.Run(req.Context(), p); err != nil {
        return php.Null(), err
    }
    return vm.Call(req.Context(), "price", php.Int(10))
}
```

示例需要 `context`、`time` 和 `php "github.com/AliceSync/go-php"`，入口程序须声明 `price`。`go run ./examples/runtime` 演示如何让不同版本池共享一次请求预算。

- 请求限制字段为零时，该项不设累计上限。负数返回 `php.ErrInvalidLimits`。请求预算不支持嵌套。每次执行取单次上限与请求剩余量中的较小值。深度和数组宽度按单次上限检查。累计分配量是解释器的逻辑计费，未覆盖 Go 堆、编译、宿主 I/O 和全部缓存。
- `Timeout` 从创建请求起算，覆盖调用之间的等待和池排队。调用上下文和 VM 限时可以进一步缩短期限。只要仍携带请求值，`context.WithoutCancel` 也不会解除请求本身的限制。宿主回调应响应传入上下文。独立调用 `Compile`、执行前转换输入和池的 `read` 不消耗解释器步数。回调内部的数据转换和 [`c.Charge`](OPERATIONS.md#host) 计入执行预算。
- `req.Stats()` 可并发读取已结束执行的总次数、步数、累计分配字节、输出字节和最大调用深度。异常退出也计入。`vm.LastStats()` 和 `pool.Report.Stats` 只记录单次执行。重置 VM 不清除请求累计值。
- `Run`、`RunFile`、[`RunSession`、`RunFileSession`](SESSION.md)、`Eval`、`Call`、`Next`、`ThrowInto` 和 `CloseGenerator` 等每次顶层执行各计一次。`MapInts` 整批计一次。若需要关闭生成器，给清理调用预留时间、资源和执行次数。请求取消或强制停止不能保证脚本清理代码得到执行。
- 同一请求只允许一个 VM 正在执行，并发占用返回 `php.ErrRequestBusy`。已用尽执行次数或步数时，在进入 VM 前返回匹配 `php.LimitExecutions` 或 `php.LimitSteps` 的[限额错误](OPERATIONS.md#errors)。请求已关闭时检查 `context.Canceled` 或 `context.DeadlineExceeded`。拒绝进入时不会增加次数、触发异常观察器或覆盖 VM 的上次记录。内存和输出上限按逻辑计费检查。使用 `WithFS` 时，[文件大小预检](OPERATIONS.md#fs-limits)也可能拒绝本次分配。
- 请求通过显式传入的上下文关联。另传 `context.Background()` 将开始独立计量。Go 宿主负责把请求上下文传给整条调用链。需要并发扇出时，分别设置预算并限制并发数。

## 向指定执行投递错误

在启动前调用 `ctx, target := php.WithExecution(req.Context())`，将 `ctx` 传给且仅传给一次 `vm.Run`、`vm.Call` 或 `p.Run`。把 `target` 交给投递方，无需共享 VM 指针。

```go
func notify(ctx context.Context, target *php.Execution, resultReady <-chan struct{}, cause error) error {
    select {
    case <-target.Started():
        return target.InjectError(cause)
    case <-resultReady:
        return php.ErrNotRunning
    case <-ctx.Done():
        return ctx.Err()
    }
}
```

`resultReady` 由执行方在调用返回时关闭。示例只演示同步时机。真实业务应在需要通知时投递。

- 启动和结束通道按需创建，每个通道在同一句柄内保持唯一。结束后首次订阅也会立即看到已关闭的通道。`Started()` 在 VM 接受投递时关闭。`Done()` 在 VM 结束本次执行并释放独占状态后关闭。`RunSession` 包含同步会话回调。`Done` 关闭后，池的 `Run` 可能还要读取结果，两种入口都还要清理会话。排队被拒绝、输入无效或预算预检失败均可能没有进入 VM，两个通道都不会关闭。等待方应同时等待调用返回或上下文结束。
- 使用已消费的句柄上下文再次进入 VM 会得到 `php.ErrExecutionUsed`。下一次调用从 `req.Context()` 派生新句柄。只需要累计计费时可直接传 `req.Context()`。
- 退出后再投递返回 `php.ErrNotRunning`，即使同一槽位正服务其他请求。返回 `nil` 表示本次执行已接收，检查点到来前仍可能有其他错误发生。每次仅容纳一条待处理错误，重复投递返回 `php.ErrErrorPending`。处理完可再次投递。传入 `nil` 返回 `php.ErrNilError`。
- `target.InjectError` 与 `vm.InjectError` 使用同一待处理位置。后者始终以当前 VM 为目标，不识别请求。池和异步任务优先用句柄。在同步 Go 回调中直接返回错误或使用 `Call.Raise`。参见[投递时机及强制停止](ERRORS.md)。

相关测试包括[预算与句柄](../request_test.go)、[排队和取消](../request_cancel_test.go)及[池内调试与诊断](../pool/runtime_test.go)。
