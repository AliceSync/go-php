# PHP 运行时诊断

[异常及 Go 错误链](ERRORS.md) · [兼容范围](COMPATIBILITY.md) · [测试及示例](../diagnostic_test.go)

默认不收集诊断。`php.WithDiagnostics` 开启后使用基础指令执行，避免快速路径跳过读取检查。即使同时设置 `WithOptimizations(true)` 也会关闭可选优化。建议先在预发布环境测量开销。

## 观察缺失文件和数组键

```go
vm := php.New(php.WithDiagnostics(php.DiagnosticConfig{
    Categories: php.DiagnosticMissingInclude | php.DiagnosticUndefinedKey,
    MaxEvents:  8,
    Observe: func(_ context.Context, d php.Diagnostic) {
        fmt.Println(d.Level, d.Category, d.Line)
    },
}))
v, err := vm.Eval(context.Background(), `return include 'absent.php';`)
if err != nil {
    return err
}
stats, err := vm.LastDiagnostics()
if err != nil {
    return err
}
fmt.Println(v.Bool(), stats.Warnings, stats.Dropped) // false 1 0
```

当前支持 12 类 Warning 和 5 类 Notice。`php.WithDiagnostics(php.DiagnosticConfig{})` 只计数。`Levels` 和 `Categories` 分别按级别和类别过滤，两者都匹配才处理。各自为零表示不限制，可用 `|` 组合。过滤发生在统计、通知、提升之前。

| 级别 | 类别常量 | 范围 |
| --- | --- | --- |
| `DiagnosticWarning` | `DiagnosticUndefinedVariable` | 读取尚未赋值或已取消绑定的变量。显式 `null` 不触发 |
| `DiagnosticWarning` | `DiagnosticUndefinedKey` | 读取不存在的数组键。存在的键对应 `null` 时不触发 |
| `DiagnosticWarning` | `DiagnosticInvalidOffset` | 字符串越界，或在 `null`、布尔值、数值上读下标 |
| `DiagnosticWarning` | `DiagnosticUndefinedProperty` | 在 `null` 上读属性，或对象缺少属性且没有 `__get` 处理 |
| `DiagnosticWarning` | `DiagnosticMissingInclude` | `include` 或 `include_once` 查找失败。缺失的 `require`、非法路径、文件系统故障沿用原有异常规则 |
| `DiagnosticWarning` | `DiagnosticArrayToString` | 在 `echo`、拼接和显式字符串转换等解释器文本转换路径遇到数组 |
| `DiagnosticNotice` | `DiagnosticDynamicProperty` | 给普通用户类创建未声明的实例属性，在写入前通知。既有属性、由 `__set` 处理的写入和 `stdClass` 及其子类不触发 |
| `DiagnosticWarning` | `DiagnosticCountRecursion` | 递归计数遇到当前路径中的数组，跳过循环边 |
| `DiagnosticWarning` | `DiagnosticNonNumeric` | `array_sum` 读取带非数字尾部的数值字符串 |
| `DiagnosticWarning` | `DiagnosticTrimRange` | 清理字符清单中的无效范围 |
| `DiagnosticWarning` | `DiagnosticInvalidArrayValue` | `array_flip` 或 `array_sum` 跳过不支持的元素 |
| `DiagnosticWarning` | `DiagnosticByReference` | 内部回调传入普通值，或[展开 `Traversable`](ARRAYS.md#append) 传给引用形参，只允许改写临时副本 |
| `DiagnosticWarning` | `DiagnosticNumericCast` | `sprintf` 的数值字段接收对象，或整数字段接收超出范围的浮点数、无穷或 NaN |
| `DiagnosticNotice` | `DiagnosticIndirectModification` | 间接修改按值返回的 `ArrayAccess` 偏移，无对象句柄可写回 |
| `DiagnosticNotice` | `DiagnosticLossyConversion` | 弱类型整数形参转换时丢失小数部分 |
| `DiagnosticNotice` | `DiagnosticDeprecatedNull` | 部分非空标量内置参数在弱类型模式下接收 `null` |
| `DiagnosticNotice` | `DiagnosticFormatPrecision` | `sprintf` 浮点精度被截到 53 |

运行 `go run ./examples/errors -all` 可查看[按类别提升警告](../examples/errors/cases.go)的例子。开关和错误快照见[诊断测试](../builtin_limits_test.go)。

在池中设置 `pool.Config.Diagnostics`，传入 `*php.DiagnosticConfig`。建池时复制配置，回调可跨槽位并发执行。调用结束后从 `pool.Report.Diagnostics` 读取本次计数。见[池内验证](../pool/runtime_test.go)。

## 控制行为与成本

- `Warnings` 和 `Notices` 统计匹配的事件。`MaxEvents` 限制一个顶层执行中调用 `Observe` 的总次数，非正值取 64，上限 4096。超出部分只跳过通知，继续计数及执行提升策略。`Dropped` 统计因上限而跳过的通知。未配置 `Observe` 时为零。
- 设置 `Promote: php.DiagnosticWarning` 可将通过过滤的 Warning 提升为可捕获的 `RuntimeException`，也可选择 Notice 或两者。先通知，再提升。`Promoted` 统计已提升的次数。每次提升会消耗分配预算。PHP 的 `getCode()` 对应 `int64(d.Category)`。Go 可声明 `var d php.Diagnostic`，再用 `errors.As(err, &d)` 读取原因。脚本捕获后，可改用 `vm.LastError()` 返回的错误快照。普通通知不影响 `LastError`。
- `LastDiagnostics()` 返回最近一次顶层执行的计数，失败也可读。忙时返回 `php.ErrBusy`。嵌套调用和引入文件共享计数。每次 `Next` 或 `ThrowInto` 重新计数。两种重置都会清零并保留配置。与共享请求预算配合使用时，计数仍按单次执行划分。
- `Observe` 在执行线程同步调用。不可重入同一个 VM、长期持有上下文或阻塞。共享同一选项的不同 VM 可以并发通知。观察器 panic 会引发不可捕获的 `php.ErrAborted`。取消和资源限制同样无法被 PHP 拦截。
- 消息使用固定类别，无变量名、键、属性名或失败路径。`Line` 是当前 PHP 指令的行号，无 PHP 栈时为零。`IncludeFile: true` 另提供当前脚本的逻辑文件名，默认 JSON 编码跳过此字段。异常本身仍有来源和调用栈，记录日志时应独立脱敏。

## 兼容边界

`isset`、`empty`、`??` 和 `??=` 的静默读取不报告缺失。用于计算下标或属性名的表达式仍正常求值。公开的类型错误、访问控制、未初始化的强类型属性等继续使用原有异常路径。可选诊断不会改写 GPHO 格式，源码和加载的指令包都从指令顺序恢复静默读取标记。

这是项目定义的事件子集。级别和类别数值不对应 PHP 的 `E_*` 常量。动态属性创建归入 Notice。未实现 PHP 的 `error_reporting`、`set_error_handler`、`@`、完整弃用提示或原生消息格式。链式读取可能产生多条事件。参数求值先于回调或函数的引用绑定，未定义的输出参数也可能产生读取诊断。闭包捕获、隐式类型转换和部分内建函数的诊断覆盖有限。
