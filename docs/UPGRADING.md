# 升级与部署检查

## 先排查重名

使用 `go run ./examples/builtins -list` 查看当前运行时提供的全局函数。[内置函数手册](BUILTINS.md)列出了签名和可运行示例。

- 本轮新增全局函数 `array_replace`。已有同名 Go 绑定或 PHP 封装时，先改名再加载脚本。它按键浅覆盖，保留整数键，详见[数组示例](ARRAYS.md#replace)。
- PHP 全局函数与内置函数重名时会报 `Error`。函数名忽略 ASCII 大小写。将业务函数移到命名空间或改名。
- `vm.Bind` 和 `vm.Register` 拒绝覆盖内置函数。用 `errors.Is(err, php.ErrBuiltinConflict)` 区分此类冲突。不要静默跳过绑定，否则脚本可能调用签名或行为不同的内置函数。
- `php.BuiltinNames()` 每次返回已排序的独立切片。它不包含类和常量。还需检查 `ArrayAccess`、`Countable`、`IteratorAggregate`、`Stringable`、`RoundingMode`，以及 `COUNT_*`、`ARRAY_FILTER_USE_*`、`PHP_ROUND_HALF_*` 和 `SORT_LOCALE_STRING`。已有 `Iterator` 实现需提供 `rewind`、`valid`、`current`、`key` 和 `next`。

```go
vm := php.New()
if err := vm.Bind(`App\trim`, func(s string) string { return "app/" + s }); err != nil {
    return err
}
v, err := vm.Eval(ctx, `namespace App; return trim(\trim(" X "));`)
// v.String() == "app/X"
```

## 核对脚本行为

| 范围 | 升级检查 |
| --- | --- |
| 内置固定形参支持命名传参 | `count(value: [1])` 返回 1。Go 绑定继续使用位置参数。命名实参的拼写见手册 |
| `count`、`array_keys`、`intval` 的可选参数 | `count($a, COUNT_RECURSIVE)` 递归统计数组，`array_keys($a, null, true)` 只取值严格等于 `null` 的键，`intval('ff', 16)` 返回 255 |
| 数组引用 | `unset($x)` 解除最后一个外部引用后再复制，修改副本不会连带修改原元素。已经分离的两个成员可能仍共享引用，见[示例](ARRAYS.md#iterate)。`f(...$a)` 的引用形参可写回数组变量 |
| 可迭代对象 | 实现 `Iterator` 或 `IteratorAggregate` 的对象使用迭代协议。展开、委托和收集都可能运行用户代码，并推进生成器 |
| 排序 | 单数组排序校验标志类型，无法识别的整数标志回退到普通比较。多列排序仍会拒绝非法标志。区域比较固定为 C 规则 |
| 可选诊断 | 默认关闭。若启用全部类别并将 Warning 或 Notice 升级为异常，请复核[诊断类别](DIAGNOSTICS.md)和回调引用处理 |
| 数组复制 | [引用与键历史](ARRAYS.md#replace)会影响按引用回调、单元素 `array_diff`、`iterator_to_array($a, false)` 及空表排序。请复核依赖副本写回或下一个整数键的代码 |
| 执行预算 | 直接绑定可减少扫描，已解绑引用或空表排序有时需额外检查持有者。用 `LastStats` 复核 `MaxSteps`、`MaxDepth`、`MaxMemory` 和 `MaxArray`。[本轮计数对照](PERFORMANCE_CHECKS.md) |

## 核对 Go 接入

- 用 [`php.NewChecked`](OPERATIONS.md#limits) 在启动时发现配置错误。负数限制返回 `php.ErrInvalidLimits`，`nil` 选项返回 `php.ErrInvalidOption`。继续使用 `php.New` 时要检查执行返回的配置错误。
- [`php.FromGo`](USAGE.md#values) 对新建数组和字节复制应用默认上限。使用自定义上限时改用 `vm.FromGo`。绑定参数复制、返回值转换和 `c.FromGo` 消耗本次执行预算，按实际输入复核配额。
- 使用 `WithFS` 时，文件大小预检与流式读取都能报告 `php.LimitSteps` 或 `php.LimitMemory`。仅触及固定源码上限时仍用 `php.ErrLimit` 判断。检查请求剩余步数时注意[预检拒绝的计费](OPERATIONS.md#fs-limits)。
- 按调用收紧 `MaxArray` 时，[会话内保留的数组](REQUEST.md#收紧单次上限)也会受限。读取宿主错误请使用 [`errors.Is` 和 `errors.As`](ERRORS.md#宿主错误链)。
- [池](WEB.md#pool)的 `Bind`、`read` 和 `Probe.Check` 发生 panic 时改为返回错误。原先在调用方 `recover` 的逻辑改用 `errors.Is(err, php.ErrHostPanic)`。需要定位资源超限时用 [`*php.LimitError`](OPERATIONS.md#errors)。

## 最后部署

1. 运行 `bash scripts/test.sh check` 和业务回归。可选用[本机 PHP 对照](TESTING.md#reference)核对目标环境。运行 `go run ./examples/errors -all` 查看错误桥接与强制停止。
2. 先部署运行时，再部署脚本。GPHO 版本仍为 1，执行计划在编译和加载时派生。[旧版样本测试](../builtin_v2_test.go)验证 v0.1.0 样本能读取、执行并按原字节写回。格式可读不保证旧运行时拥有新函数或接口。
3. 保留已验证的旧运行时和配套脚本包。回滚时成对切换。加密包仍需校验来源、密钥和发布版本，见 [部署指南](DEPLOY.md)。
