# 多文件项目、虚拟文件系统和 SPL

[完整示例](../examples/project/) · [依赖预检、预热与回滚](DEPLOY.md) · [路径规则](ARCHITECTURE.md#modules) · [错误处理](ERRORS.md) · [速度和内存](PROJECT_BENCH.md)

```sh
go run ./examples/project
```

```text
local 500 cents
remote 850 cents
offline 1200 cents
```

[Go 入口](../examples/project/main.go)编译并加密运费规则，打开包后创建 VM 池。[PHP 入口](../examples/project/app/main.php)用 `include` 读取配置，通过 `spl_autoload_register` 加载独立插件。插件继承项目中的类。第三笔请求模拟上游故障，PHP 捕获 `HostError`，返回配置中的备用价格。示例使用临时密钥，只有内存中的模块包经过加密。二进制内嵌的源文件和独立插件均为明文。

## 选择加载方式

| 场景 | Go 接口 | 编译和缓存范围 |
| --- | --- | --- |
| 明确的文件清单 | `CompileModules(files)` 或 `CompileFS(fsys, names...)`，再用 `WithModules(m)` | 启动时编译，共享只读模块。允许任意合法扩展名 |
| 大型类库 | `CompileProject(ctx, fsys)` 或 `m.Prepare(ctx)`，再用 `WithProject(p)` | 增加全项目类型索引和可共享的链接结果，按需执行文件 |
| 预编译发行包 | `LoadModulesContext` 或认证解密后调用 `m.Prepare(ctx)` | 每个版本只需构建一次索引。包中不保存进程指针或回调 |
| 动态脚本、插件 | `WithFS(fsys)` | 首次加载时读取并编译，成功后保留至该 VM 重置。不同会话不共享动态缓存 |

`CompileFS` 和 `CompileProject` 都检查读取和关闭错误。`CompileProject` 遍历可信的 [`fs.FS`](https://pkg.go.dev/io/fs)，只选取小写 `.php` 后缀的普通文件，跳过标记为符号链接的目录项。限制为 16,384 个文件，每个最多 1 MiB，总源码最多 32 MiB。`Prepare` 另限制类型数、直接接口和 trait 引用数之和不超过 131,072。打包有[独立的大小和结构限制](OPCODE.md)。需要排除测试目录、限定路径或读取 `.inc` 时，使用显式清单。

```go
func start(ctx context.Context, source fs.FS) (*pool.Pool, error) {
	project, err := php.CompileProject(ctx, source)
	if err != nil {
		return nil, err
	}
	return pool.New(pool.Config{
		Project: project,
		Entry: "main.php",
		Size: 8, MaxWaiting: 16,
		Limits: php.Limits{Timeout: 100 * time.Millisecond},
	})
}
```

`pool.Config` 中 `Entry` 和 `Program` 二选一，`Project` 和 `Modules` 最多选一。可另配 `FS` 和 `PSR4`。动态入口在请求时读取。池在每次请求结束后清除加载记录、SPL 队列、类表、全局变量及动态文件缓存，保留 Go 绑定和宿主配置。多个槽位共用的 FS 及回调需要支持并发。线上更新宜构建并验证新项目和新池，再切换新请求。

## SPL 加载流程

```php
<?php
spl_autoload_register(function (string $class) {
    if ($class === 'Shop\\Tax') {
        require_once __DIR__ . '/rules/Tax.php';
    }
}, prepend: true);

if (!class_exists('Shop\\Tax', autoload: false)) {
    spl_autoload_call('Shop\\Tax');
}
return Shop\Tax::rate();
```

1. `new`、静态成员、类常量、可调用检查、继承、接口和 trait 解析会先查已加载类型。`::class`、`instanceof` 和 `catch` 类型匹配不启动加载。
2. PHP 队列按注册顺序调用，`prepend: true` 插到队首。参数是去掉开头反斜线的类名，保留请求的大小写。新加入的加载与检查函数名由解释器保留，不能再注册同名 Go 绑定。回调返回值不决定成功，实际声明目标类型才算命中。回调抛出的异常立即向外传播。
3. 仍未命中时查 `Project` 类型索引，最后尝试宿主配置的命名空间目录。每条路径先查已编译模块，再查动态 FS。两种宿主策略都不出现在 `spl_autoload_functions()` 中。
4. 同名递归查找不会重复调用队列，可以嵌套加载其他类。加载与调用者共用步数、深度、内存和截止时间。捕获异常后不会缓存查找失败，但已执行的模块和产生的副作用仍保留。

| 接口 | 约定 |
| --- | --- |
| [`spl_autoload_register($callback = null, $throw = true, $prepend = false)`](https://www.php.net/manual/en/function.spl-autoload-register.php) | 闭包、函数名、公开方法、可调用对象或 Go 绑定。重复注册不插入第二份。非法回调抛 `TypeError`，`throw: false` 不抑制 |
| `spl_autoload_unregister($callback)`、`spl_autoload_functions()` | 按回调身份删除、查看队列。遍历时增删从下一次查找生效 |
| `spl_autoload_call($class)`、`spl_autoload($class, $file_extensions = null)` | 前者显式调用队列。后者将名称按 ASCII 转小写，反斜线换为斜线，从虚拟根依次尝试 `.inc` 和 `.php`，可传逗号分隔的后缀。空参数注册使用这个默认加载器 |
| `class_exists`、`interface_exists`、`trait_exists`、`enum_exists` | 第二参数 `autoload` 默认 `true`。枚举也满足 `class_exists` |

Go 绑定也能参加队列。例如 `vm.Register("load_rule", fn)` 后，在入口调用 `spl_autoload_register("load_rule")`。`fn` 通过 `c.RequireOnce("rules/Tax.php")` 在当前 VM 的全局作用域加载文件，直接返回其错误可保留原异常。先用允许名单将类名映射到路径。`*php.Call` 只在当前同步回调中有效。

宿主可用 `opt, err := php.PSR4(map[string]string{"Shop\\": "src", "": "vendor"})`，检查 `err` 后传入 `php.New(opt, php.WithFS(fsys))`。匹配区分大小写，从最长前缀开始尝试，`Shop\Tax` 对应 `src/Tax.php`，空前缀对应 `vendor/Shop/Tax.php`。目录 `"."` 表示虚拟根。每个前缀只支持一个目录，采用 [PSR-4](https://www.php-fig.org/psr/psr-4/) 的命名映射，不解析 Composer 配置或依赖包。

## 文件与执行边界

- 默认没有宿主文件访问权限。`WithModules` 和 `WithProject` 以最后传入者为准。`WithFS` 是额外的执行权限，必须只挂载可信源码。路径校验无法约束 FS 内部对符号链接或别名的处理，宿主需保证目录边界、内容来源和版本一致性。
- [`include`](https://www.php.net/manual/en/function.include.php) 和 `include_once` 遇缺失默认返回 `false`。可通过[诊断接口](DIAGNOSTICS.md)通知或提升为异常。`require` 和 `require_once` 抛 `Error`。拒绝访问、读写失败、路径越界和解析失败都有独立错误，不能作为缺失回退。四者共用规范路径的加载记录。
- 每个会话最多成功缓存 1,024 个动态文件和 8 MiB 源码，单文件至多 1 MiB。未缓存路径的查找与读取都消耗执行预算。`Stat` 提前拒绝和流式读取均可报告具体的步数或分配限额。解析或关闭失败时，已读字节仍计费。详见[计量与错误分类](OPERATIONS.md#fs-limits)。
- 文件系统可实现 `OpenContext(context.Context, string) (fs.File, error)`。阻塞读取或目录遍历需要宿主自己支持取消。
- `ClassFile` 查顶层类、接口、trait 和枚举，按 ASCII 忽略大小写，重名在 `Prepare` 阶段拒绝。条件声明不进入索引。`HasFile` 只查精确的静态路径。准备阶段不执行 PHP，也不保证所有外部依赖可解析。
- 普通顶层声明在文件执行前链接。已有可执行语句之后的依赖型声明用 `DECLARE_TYPE` 在语句位置链接，允许先注册加载器或引入父类。跨文件循环、文件内复杂前向引用、在加载器里修改队列等时序与 Zend 可能不同。推荐独立入口注册回调，每个文件只声明一组依赖明确的类型。
- `Project.Stats().PrelinkedTypes` 表示可预链接的类型数。小型声明组可共享只读描述，包括类常量、静态属性和实例属性的初始化代码。准备阶段不运行初始化表达式，计算结果及递归初始化标志只存于各 VM。[隔离与失败重试测试](../class_state_test.go)运行时若 SPL 提供了另一份同名依赖，或遇到冲突、预算和取消检查点，仍走常规链接。模块正文、静态变量与枚举实例始终按会话处理。
