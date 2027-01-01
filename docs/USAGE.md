# Go 接入指南

[首页与完整程序](../README.md) · [内置函数手册](BUILTINS.md) · [错误处理示例](../examples/errors/) · [数组与顺序](ARRAYS.md) · [PHP 兼容表](COMPATIBILITY.md) · [限制与错误](OPERATIONS.md) · [加密发布](OPCODE.md)

本文以 `php "github.com/AliceSync/go-php"` 导入包。示例函数可直接放进调用方。下方各函数按需导入 `context`、`errors`、`fmt` 和 `time`。

| 场景 | 入口 | 返回值与状态 |
| --- | --- | --- |
| 一次性脚本 | `vm.Eval(ctx, src)` | 每次编译。无显式 `return` 时得到 `null` |
| 重复调用 | `php.Compile(src)` → `vm.Run(ctx, p)` → `vm.Call(ctx, name, args...)` | `Run` 执行顶层代码并注册声明。无显式 `return` 时得到 `null` |
| 并发处理独立请求 | [`pool.New` → `p.Run(ctx, input, read)`](WEB.md#pool) | 共享只读程序，每次独占一个 VM，返回前重置或丢弃。输入变量为 `$input` |
| 一次入池，多次调用 | [`p.RunSession(ctx, input, fn)`](SESSION.md) | `fn` 收到 `*php.Call` 和入口返回值。Go 继续调用 PHP，共享预算，退出后清理 |
| 处理 UTF-8 与 JSON | [字符串和 JSON](TEXT_JSON.md) | 可从 PHP 直接调用，也可用 `vm.Call(ctx, "mb_strlen", php.String("茶"))` |
| 指定逻辑文件名 | `php.CompileFile(name, src)` | `name` 用于报错、魔术常量和相对路径解析。源码由调用方提供 |
| 模板 | `php.CompileTemplate(name, src)` | 保留起始标签前的普通文本。用 `php.WithOutput(w)` 收集输出 |
| 多文件 | `php.CompileModules(files)` 或 `php.CompileFS(fsys, names...)` → `vm.RunFile(ctx, name)` | 使用 `WithModules(m)` 提供已登记模块。无显式 `return` 时得到整数 `1` |
| 虚拟文件 | `php.New(php.WithFS(fsys))` | `include` 与 `require` 按需读源文件，见[虚拟文件与 SPL](PROJECT.md) |
| 多类项目 | `m.Prepare(ctx)` → `php.New(php.WithProject(p))` | 共享类型索引和不可变的链接结果，支持[池入口](WEB.md#pool) |
| 已打包程序 | `php.OpenProgramContext` 或 `php.OpenModulesContext` | 认证并解密后得到只读程序或模块集，[加载示例](OPCODE.md#open) |

<a id="compile"></a>

## 编译一次，调用多次

`Compile` 不执行脚本。先在每个 VM 上运行一次含函数或类声明的程序，再重复调用。对同一 VM 重复运行这些声明会报重名错误。

```go
func prices(ctx context.Context) ([]int64, error) {
	p, err := php.Compile(`function price(int $n): int { return $n * 2; }`)
	if err != nil {
		return nil, err
	}
	vm := php.New(php.WithTimeout(100 * time.Millisecond))
	if _, err := vm.Run(ctx, p); err != nil {
		return nil, err
	}
	return vm.MapInts(ctx, "price", []int64{2, 5, 8}) // [4 10 16]
}
```

单次调用用 `v, err := vm.Call(ctx, "price", php.Int(21))`。`MapInts` 只接受单个整数参数和整数返回值。整批共享预算，出错时返回 `nil` 和错误，已发生的副作用保留。编译也要支持取消时用 `CompileContext` 或 `CompileFileContext`。

| PHP 目标 | Go 调用 |
| --- | --- |
| 命名函数或静态方法 | `vm.Call(ctx, "price", n)` 或 `vm.Call(ctx, "Tax::rate")` |
| 闭包或其他可调用值 | `vm.Invoke(ctx, fn, args...)` |
| 构造实例，调用方法 | `vm.NewObject(ctx, "Cart", args...)`、`vm.CallMethod(ctx, cart, "total")` |
| 读写属性 | `vm.GetProperty(ctx, obj, "id")`、`vm.SetProperty(ctx, obj, "id", php.Int(7))`，遵守可见性及属性类型 |
| 全局变量和常量 | `vm.Set("limit", 3)`、`vm.Get("limit")`、`vm.Define("CAP", 10)`。变量名可带 `$`，常量区分大小写 |

已有 `php.Value` 时可用 `vm.SetValue("input", input)`，省去通过 `any` 传值的开销。它与 `Set` 执行相同的变量名、会话归属和数组大小检查，保留数组写时复制行为。可直接传 Go 类型的接口仍是 `Set`。[完整示例](../example_test.go)

[排名示例](../examples/embed/main.go)演示了 Go 传入记录、PHP 构造对象、Go 再调用其方法的完整流程。

## PHP 调用 Go

普通回调错误会成为可捕获的 `HostError`。无错误返回值的回调可调用 `c.Raise(err)` 后立即返回。业务异常用 `php.Throw`，强制终止用 `php.Abort`。用 `vm.LastError()` 查看最近一次执行的诊断。见[双向传递与错误链](ERRORS.md)。

**`Bind`** 适合普通 Go 函数。第一个参数可为 `context.Context` 或 `*php.Call`，之后支持标量、`php.Value`、`[]byte`、`[]php.Value`、`[]php.Pair` 及变参。返回形式为无返回值、单值、`error` 或 `(值, error)`。绑定名不能与已注册函数或内置函数重名。`php.BuiltinNames()` 返回按名称排序的独立切片。`errors.Is(err, php.ErrBuiltinConflict)` 可以识别与内置函数的冲突。见[检查方法](UPGRADING.md)。

- Go 整数参数只接收范围内的 PHP 整数，字符串 `"7"` 会报错。浮点参数接受整数或浮点数。`[]byte` 对应 PHP 字符串。
- `[]php.Value` 只接收按顺序从 0 连续编号的列表。接收任意 PHP 数组用 `[]php.Pair` 或 `php.Value`。绑定参数不支持 Go map。Go 返回值按[数据转换规则](#values)处理。复制 `[]byte`、`[]php.Value`、`[]php.Pair` 参数和转换返回值均使用本次执行预算。
- 函数需处理外部调用时，将请求上下文传给下游。宿主工作用 [`c.Charge`](OPERATIONS.md#host) 主动计费。VM 无法强行终止阻塞的 Go 函数。

**`Register`** 适合检查原始类型、回写参数或从 Go 重新调用 PHP。下例由 PHP 把闭包传给 Go，Go 通过 `c.Invoke` 调用它。

```go
func square(ctx context.Context) (php.Value, error) {
	vm := php.New()
	err := vm.Register("apply", func(c *php.Call, args []php.Value) (php.Value, error) {
		if len(args) != 2 {
			return php.Null(), fmt.Errorf("apply expects a callable and one value")
		}
		return c.Invoke(args[0], args[1])
	})
	if err != nil {
		return php.Null(), err
	}
	return vm.Eval(ctx, `return apply(fn($x) => $x * $x, 9);`) // 81
}
```

回调内用 `c.Call`、`c.Invoke`、`c.CallMethod`、`c.GetProperty`、`c.SetProperty`、`c.Get` 或 `c.Set`，共享外层预算。直接调用忙碌的 VM 通常返回 `php.ErrBusy`。`*php.Call` 和参数切片只在当前回调的 goroutine 内有效。`c.NewObject`、`c.MapInts`、`c.Next`、`c.ThrowInto` 和 `c.CloseGenerator` 也可在回调内使用。[有效期与示例](SESSION.md)

`c.SetArg(0, php.Int(42))` 可以回写第一个 PHP 实参，要求实参是可写变量、数组位置或属性。从 Go 直接传入的 `php.Value` 无法提供 PHP 引用参数所需的变量地址。

<a id="values"></a>

## 数据转换

`vm.Set` 和 `vm.Define` 自动转换 Go 输入。`vm.Call` 和 `vm.Invoke` 的实参需要先构造为 `php.Value`。

| 转换接口 | 数组和分配限制 |
| --- | --- |
| `php.FromGo(x)` | 新建数组和复制 `[]byte` 使用[默认上限](OPERATIONS.md#limits)。已有 `php.Value` 的归属由接收它的 VM 检查 |
| `vm.FromGo(x)`、`vm.Set`、`vm.Define` | 使用该 VM 的 `MaxArray` 和 `MaxMemory`，校验已有数组的宽度和句柄归属。每次转换单独计量，不计入后续执行或请求预算 |
| `c.FromGo(x)`、`c.Set` | 仅在当前 Go 回调内使用，计入本次执行的步数和分配预算 |

转换前先限制输入总量。每个新建数组在分配前按 `64 + 128 × 项数` 字节计费，重复展开的切片或 map 分别计费。`[]byte` 按复制的字节数计费。复用已有 `php.Value` 不重复计算其构造成本。[转换测试](../conversion_test.go)

| 操作 | 规则 |
| --- | --- |
| 构建值 | `php.Null()`、`php.Bool`、`php.Int`、`php.Float`、`php.String`。`php.Value` 零值是 `null` |
| 校验类型 | 先用 `v.Kind()` 或 `v.IsNull()`。`v.Int()`、`v.Float()`、`v.Bool()` 和 `v.String()` 会转换值 |
| 列表 | `php.List(php.Int(1), php.String("x"))`，或 `php.FromGo([]int{1, 2})` |
| 有序键值 | `php.Array(php.Pair{Key: php.String("id"), Value: php.Int(7)})` 返回 `(Value, error)`。也可给 `vm.Set` 传 `[]php.Pair`。[混合键示例](ARRAYS.md#host) |
| 容器 | `[]byte` 转字符串，`[]php.Pair` 按键值构造数组，其他支持的数组和切片按位置转换。map 只支持字符串键，先按字节序排序，再按 [PHP 键规则](ARRAYS.md#keys)转换 |
| 空值 | `nil` 转 `null`。`[]int(nil)` 和 `map[string]any(nil)` 转空数组，`[]byte(nil)` 转空字符串 |
| 读数组 | `item, ok := v.Lookup(php.String("id"))` 区分缺键和 `null`。`p, ok := v.PairAt(i)` 读取遍历位置 `i` 的键值对。`v.Pairs()` 返回有序浅拷贝，`v.Len()` 返回项数 |
| 字符串和对象 | 字符串长度按字节。Go 的 `v.String()` 对对象返回类名，脚本内字符串转换可执行 `__toString` |

`FromGo` 拒绝超出 `int64` 的无符号数、递归转换深度超过 64 的 Go 值和不支持的类型。重复使用只读纯数据时，直接传原来的 `php.Value`。用 `Pairs()` 重建数组可能改变[追加位置](ARRAYS.md#append)，也不会深拷贝嵌套对象。[输入复用的计时和限制](PREPARED.md)

## 模块和生成器

```go
func first(ctx context.Context) (err error) {
	m, err := php.CompileModules(map[string]string{
		"main.php":  `require_once __DIR__ . '/types.php'; return tasks();`,
		"types.php": `enum State: string { case Ready = "ready"; }
		              function tasks(): Generator { yield 7 => State::Ready->value; }`,
	})
	if err != nil {
		return err
	}
	vm := php.New(php.WithModules(m))
	g, err := vm.RunFile(ctx, "main.php")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, vm.CloseGenerator(ctx, g)) }()
	key, value, ok, err := vm.Next(ctx, g)
	if err != nil {
		return err
	}
	if ok {
		fmt.Println(key.Int(), value.String()) // 7 ready
	}
	return nil
}
```

- `require` 每次执行。`require_once` 已加载时返回 `true`。`require_one` 是此项目的别名。路径规则见[虚拟模块](ARCHITECTURE.md#modules)。
- `vm.Next` 首次启动生成器，随后每次推进一条。`ok=false` 表示结束，`yield null` 仍有 `ok=true`。若先调用了 `current`，`Next` 会越过当前条目。
- `vm.ThrowInto(ctx, g, err)` 向已经暂停的生成器投递异常，返回值与 `Next` 相同。[生成器投递测试](../throwable_value_test.go)
- PHP 内可保存生成器方法，例如 `$send = $g->send(...);`，再通过 `$send(42)` 恢复生成器。[可调用语法测试](../generator_callable_test.go)
- 完整遍历后用 `vm.CallMethod(ctx, g, "getReturn")` 取返回值。提前退出时显式调用 `CloseGenerator`。Go GC 不执行 PHP 的 `finally`。
- 每次顶层 `vm.Next` 重新计量单次预算。`c.Next` 共享回调所在执行的预算。要限制整条流的资源总量，沿用同一个[请求上下文](REQUEST.md)，为清理预留执行次数。[多文件示例](../examples/modules/main.go)包含迭代、结果检查和关闭流程。

## 会话和输出

`*php.Program`、`*php.Modules` 与 `*php.Project` 可跨 goroutine 共享。并发请求可各建一个 VM，也可以从[有界池](WEB.md#pool)独占一个槽位。同一 VM 保留全局变量、声明、静态成员和模块加载记录，不可复制。仅 [`vm.InjectError`](ERRORS.md) 允许与脚本执行并发。

`vm.Reset()` 清空 PHP 状态、SPL 队列、动态文件缓存、自适应缓存、执行与诊断统计、最后的异常和 JSON 错误记录，保留 Go 绑定、错误观察器、静态模块或项目、虚拟文件系统、目录映射、限制与输出对象。旧的对象、枚举、闭包和生成器失效。保留的 Go 闭包、缓冲区可能仍含上次请求的数据。

`vm.ResetForReuse()` 也清除 PHP 状态和统计。区别在于它允许保留[已清空的帧、全局变量单元和小表](ARCHITECTURE.md#pool)，新会话的首轮计费与冷启动相同。两种重置均不可在 VM 执行中调用。

`echo`、`print` 和模板文本默认丢弃，仍计入输出预算。需要接收时给 `php.New` 传入 `php.WithOutput(w)`，其中 `w` 实现 `io.Writer`。使用模板时按目标格式转义数据。

[请求预算与定向投递](REQUEST.md) · [运行诊断](DIAGNOSTICS.md) · [分析与调试](INSPECT.md) · [多文件与自动加载](PROJECT.md) · [配置超时、步数、内存与输出](OPERATIONS.md#limits) · [读取统计和定位错误](OPERATIONS.md#errors)
