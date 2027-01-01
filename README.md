# go-php

在 Go 进程内执行 **PHP 8 语法子集**。Go 提供函数和数据，PHP 编写规则、操作对象、排序并返回结果。只依赖 Go 标准库，无需安装 PHP 或启用 cgo。[MIT 许可](LICENSE)

[内置函数手册](docs/BUILTINS.md) · [六组 PHP 示例](docs/SHOWCASE.md) · [Web 示例与虚拟机池](docs/WEB.md) · [使用指南](docs/USAGE.md) · [数组与顺序](docs/ARRAYS.md) · [不兼容点](docs/COMPATIBILITY.md) · [性能测试](docs/BUILTIN_BENCH.md) · [架构设计](docs/ARCHITECTURE.md) · [预编译与加密](docs/OPCODE.md)

**适用范围**　适合经过审核的规则脚本。没有完整的 PHP 标准库、Composer 自动加载或 Web 请求环境。支持 SPL 自动加载。`require` 和 `include` 只访问宿主提供的模块或虚拟文件系统。运行不可信代码需要[进程隔离](SECURITY.md)。

## 快速开始

在仓库根目录执行。模块要求 Go 1.26 或更高版本。已验证 Go 1.26.8 和 1.27.5。

```sh
GOTOOLCHAIN=local GOPROXY=off GOWORK=off go test ./...
go run ./examples/embed
```

[Go 程序](examples/embed/main.go)把三条记录交给 [PHP 排名类](examples/embed/rank.php)。PHP 调用 Go 评分，再按分数降序排列。同分时保留 Go 切片中的记录顺序。

```text
小林 / 53
小余 / 53
```

## 内置函数、错误与 Go 会话

| 示例 | 运行方式 | 行为 |
| --- | --- | --- |
| [内置函数手册](docs/BUILTINS.md) | `go run ./examples/builtins` | 验证 102 个函数示例，再运行 Go 提供单价、PHP 计算订单的流程。加 `-list` 看清单，传 `array_column` 等名称查看单项 |
| [错误处理](docs/ERRORS.md) | `go run ./examples/errors -all` | 捕获 Go 抛出的异常、向运行中的 PHP 投递错误、检查未捕获异常和诊断、识别超限和强制停止，验证池复用 |
| [消息预览](examples/json/) | `go run ./examples/json` | 解码 JSON，把超过整数范围的编号保留为字符串，用 `mb_strlen` 和 `mb_substr` 按码点截取，使用 `JsonSerializable` 限定输出字段 |
| [订单开票](examples/session/) | `go run ./examples/session` | Go 从池里借用一个 VM，构造 PHP 对象、调用方法，读取生成器，再归还槽位。账单合计 3,885 美分 |

普通构建无需额外开关。按需用 `GOEXPERIMENT=simd go test ./...` 验证实验向量实现。收益取决于 CPU 和输入长度。[支持的编码、JSON 选项和限制](docs/TEXT_JSON.md) · [会话回调与错误处理](docs/SESSION.md) · [实测数据](docs/EMBEDDING_BENCH.md)

## 多文件项目

```sh
go run ./examples/project
```

[运费示例](examples/project/)演示 Go 编译并加密多文件项目、创建 VM 池，PHP 通过 `spl_autoload_register` 加载插件，用 `include` 取配置，并在上游不可用时捕获 `HostError`。输出依次为 500、850、1200 美分。

[虚拟文件与预链接](docs/PROJECT.md) · [自定义加密](docs/CUSTOM_SEAL.md) · [异常与 Go 错误链](docs/ERRORS.md) · [256 个派生类的实测](docs/PROJECT_BENCH.md)

## 请求控制与在线换版

运行 `go run ./examples/runtime`。[示例](examples/runtime/main.go)预检依赖、预热两个槽位，发布两版计价规则并回滚。三次调用价格依次为 225、240、225，第四次被请求预算拒绝。

| 需求 | 接口 |
| --- | --- |
| 启动时校验配置，按调用收紧运行限制 | [`php.NewChecked`](docs/OPERATIONS.md#limits)、[`php.WithRunLimits`](docs/REQUEST.md) |
| 入口返回后继续调用 PHP，复用同一次执行的预算 | [`VM.RunSession`、`VM.RunFileSession`、`Pool.RunSession`](docs/SESSION.md) |
| 跨多次调用限制步数、分配、输出、时间和执行次数 | [`php.NewRequest`](docs/REQUEST.md) |
| 检查依赖，预热并原子切换版本 | [`Modules.Analyze`、`Modules.Prepare`、`pool.Deployments`](docs/DEPLOY.md) |
| 统计缺键、未定义变量等问题，按需转为异常 | [`php.WithDiagnostics`](docs/DIAGNOSTICS.md) |
| 按函数、类或文件分析，断点和单步检查 | [`php.WithProfiler`、`php.WithDebugger`](docs/INSPECT.md) |

诊断、分析和调试默认关闭，启用任一项都会关闭可选优化。正常执行默认启用[自适应缓存](docs/OPTIMIZER.md#adaptive)。参见[自适应缓存与诊断开销](docs/CONTROL_BENCH.md)和[对象、生成器差分测试](docs/DIFFERENTIAL.md)。

## Go 与 PHP 双向传递错误

运行 `go run ./examples/errors`。[报价示例](examples/errors/main.go)用 [`php.WithExecution`](docs/REQUEST.md) 创建单次执行句柄，从另一个 goroutine 调用 `execution.InjectError`。PHP 捕获异常后返回缓存价格，Go 用 `vm.LastError()` 和 `errors.Is` 找回原始原因。

在同步回调内直接返回 `error` 或调用 `c.Raise(err)`。用 `php.Throw` 指定公开消息，用 `php.Abort` 强制停止。执行是否失败以返回的 `err` 为准。池在 `Report.LastError` 中保留本次诊断。参见[异常转换、事件与投递边界](docs/ERRORS.md)。

## 运行复杂规则

```sh
go run ./examples/showcase -list
go run ./examples/showcase
go run ./examples/showcase -json stock/rollback
```

[六组脚本和 18 个输入](docs/SHOWCASE.md)覆盖有序排名、生成器调度、枚举状态转换、运费策略、依赖解析和库存预留。最后一条命令演示整单拒绝。第一笔订单的 B 缺货，第二笔仍能取走全部 5 件 A。

## 运行 Web 示例

```sh
go run ./examples/web
```

打开 `http://127.0.0.1:8080/`。Go 管理 HTTP 请求和商品价格，[PHP](examples/web/pricing.php)计算折扣与运费。默认订单应付 **¥735.65**。可以修改数量，查看实际执行的脚本，或并发试算 12 次。仅监听本机，无需其他服务。

打开 `http://127.0.0.1:8080/examples`。在页面上切换六组规则和输入，查看 PHP 源码、执行结果、步数和峰值调用深度。两个页面各用一个池，默认各有 4 个槽位。

[示例源码](examples/web/) · [启动参数与接口](docs/WEB.md) · [可复用的池](pool/example_test.go) · [Web 实测](docs/RUNTIME_BENCH.md)

## 在 Go 项目中调用

模块路径为 [`github.com/AliceSync/go-php`](https://github.com/AliceSync/go-php)，包名为 `php`。在已有 Go 模块中运行 `go get github.com/AliceSync/go-php@latest`。本仓库的文档和示例以当前源码为准。接入前检查[重名与部署顺序](docs/UPGRADING.md)。

本地联调时，假设调用方与 `go-php/` 同级，在调用方的 `go.mod` 中加入以下两行。

```go.mod
require github.com/AliceSync/go-php v0.0.0
replace github.com/AliceSync/go-php => ../go-php
```

将下例保存为调用方的 `main.go`，运行 `go run .`，输出 `42`。

```go
package main

import (
	"context"
	"fmt"
	"log"

	php "github.com/AliceSync/go-php"
)

func main() {
	vm := php.New()
	if err := vm.Bind("go_add", func(a, b int64) int64 { return a + b }); err != nil {
		log.Fatal(err)
	}
	v, err := vm.Eval(context.Background(), `return go_add(20, 22);`)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(v.Int())
}
```

要指定关联数组的键序，用 [`[]php.Pair`](docs/ARRAYS.md#host)。字符串键的 Go map 会先按键的字节序排列。

`Eval` 每次编译。频繁调用时，用 [`Compile → Run → Call`](docs/USAGE.md#compile) 复用程序。多个请求可以共享编译结果，每个并发会话独占一个 VM。输入已有 `php.Value` 时使用 [`vm.SetValue`](example_test.go)。

## 测试

默认测试离线运行。可选的 PHP 官方用例按固定提交和 SHA-256 获取，仅存放在本地 `.phpt-cache/`。脚本不会下载 PHP、Go 或其他工具。[数据来源和审核方法](docs/TESTING.md)

```bash
bash scripts/test.sh check       # 离线检查、乱序测试和变化输入
bash scripts/test.sh upstream    # 补齐缺少的上游用例，校验并测试
bash scripts/test.sh offline     # 严格使用本地缓存
```

## 性能

Linux amd64，Go 1.27.5 默认构建，对照 PHP 8.5.4 的 CLI、OPcache 和 tracing JIT。函数调用复用已加载的程序，不计进程启动或编译。以下结果取自同一台机器，测试版本为 [`bd60adf`](https://github.com/AliceSync/go-php/commit/bd60adfcc2f5e8970ade3f6d0c481085f2a4ac55)。

| 负载 | 实测结果 |
| --- | --- |
| [11 个内置函数场景](docs/BUILTIN_BENCH.md#builtins) | 每次处理 128 项。相比 CLI、OPcache、JIT，分别有 9、9、8 项更快。清理、拆分、拼接并累计长度为 2,505 ns，PHP CLI 为 7,949.9 ns |
| [返回完整文本和 JSON](docs/BUILTIN_BENCH.md#builtins) | 导出 128 行文本和生成 64 项发票 JSON 的耗时分别为 PHP CLI 的 0.678× 和 2.026× |
| [六个业务函数](docs/BUILTIN_BENCH.md#calls) | 轮换 18 组输入，Go 调用 PHP 的耗时为原生 CLI 的 3.460× 至 6.285× |
| [共享 VM 池](docs/BUILTIN_BENCH.md#pool) | 1、4、8、14 个槽位每秒分别完成 254,907、593,824、611,621、337,667 次调用。这里只计总吞吐 |
| [64 项回归](docs/BUILTIN_BENCH.md#paired) | 与 v0.1.0 逐轮配对，42 项耗时较低，旧版耗时除以测试版耗时的中位数为 1.010× |

[原始数据与慢项](docs/BUILTIN_BENCH.md) · [拼接、数组与新建会话](docs/BUILTIN_BENCH.md#focused) · [隔离与 GC 长测](docs/BUILTIN_BENCH.md#gc) · [复测命令](docs/BENCHMARKING.md) · [执行计划与回退](docs/OPTIMIZER.md) · [嵌入与 SIMD 历史数据](docs/EMBEDDING_BENCH.md)

## 更多示例与文档

- [模块示例](examples/modules/main.go)用 `require_once` 加载类和枚举，Go 逐条读取生成器。运行 `go run ./examples/modules`。
- [加密示例](examples/opcode/main.go)将模块编译、加密并重新加载，再绑定 Go 函数。运行 `go run ./examples/opcode`。
- [文档索引](docs/README.md) · [限制与错误](docs/OPERATIONS.md) · [验证记录](docs/TESTING.md) · [贡献指南](CONTRIBUTING.md) · [安全说明](SECURITY.md)
