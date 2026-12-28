# go-php

在 Go 进程内执行 **PHP 8 语法子集**。Go 提供函数和数据，PHP 编写规则、操作对象、排序并返回结果。只依赖 Go 标准库，无需安装 PHP 或启用 cgo。[MIT 许可](LICENSE)

[六组 PHP 示例](docs/SHOWCASE.md) · [Web 示例与虚拟机池](docs/WEB.md) · [使用指南](docs/USAGE.md) · [数组与顺序](docs/ARRAYS.md) · [不兼容点](docs/COMPATIBILITY.md) · [性能测试](docs/SHOWCASE_BENCH.md) · [架构设计](docs/ARCHITECTURE.md) · [预编译与加密](docs/OPCODE.md)

**适用范围**　适合经过审核的规则脚本。没有完整的 PHP 标准库、Composer 自动加载或 Web 请求环境。`require` 只能访问宿主预先登记的模块。运行不可信代码需要[进程隔离](SECURITY.md)。

## 快速开始

在仓库根目录执行。模块声明 Go 1.22，已验证的工具链为 Go 1.27.5。

```sh
export GOTOOLCHAIN=local GOPROXY=off GOWORK=off
go test ./...
go run ./examples/embed
```

[Go 程序](examples/embed/main.go)把三条记录交给 [PHP 排名类](examples/embed/rank.php)。PHP 调用 Go 评分，再按分数降序排列。同分时保留 Go 切片中的记录顺序。

```text
小林 / 53
小余 / 53
```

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

[示例源码](examples/web/) · [启动参数与接口](docs/WEB.md) · [可复用的池](pool/example_test.go) · [本轮实测](docs/SHOWCASE_BENCH.md)

## 在 Go 项目中调用

模块路径为 [`github.com/AliceSync/go-php`](https://github.com/AliceSync/go-php)，包名为 `php`。在已有 Go 模块中可用 `go get github.com/AliceSync/go-php` 获取已发布的版本。使用 `pool` 或 `examples/showcase/rules` 前，确认所选版本包含对应目录。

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

`Eval` 每次编译。频繁调用时，用 [`Compile → Run → Call`](docs/USAGE.md#compile) 复用程序。多个请求可以共享编译结果，每个并发会话独占一个 VM。

## 测试

默认测试离线运行。可选的 PHP 官方用例按固定提交和 SHA-256 获取，仅存放在本地 `.phpt-cache/`。脚本不会下载 PHP、Go 或其他工具。[数据来源和审核方法](docs/TESTING.md)

```bash
bash scripts/test.sh check       # 离线检查、乱序测试和变化输入
bash scripts/test.sh upstream    # 补齐缺少的上游用例，校验并测试
bash scripts/test.sh offline     # 严格使用本地缓存
```

## 性能

[六组规则](docs/SHOWCASE.md)每组轮换三个输入。与 `dd294ce` 相比，六组的池内执行均有加速，配对加速比为 **1.32× 至 1.83×**。计时包含借还 VM、传入预先转换的值、脚本执行和重置。8 个并发工作者在进程内混跑 18 个输入，含 JSON 编码与结果核对，合计约 42.9 万次/秒。

| 单核运行已加载函数 | 比旧版快 | 比 PHP CLI 快 | 比 OPcache 快 | 比 tracing JIT 快 |
| --- | ---: | ---: | ---: | ---: |
| 六组示例 | 6/6 | 0/6 | 0/6 | 0/6 |
| 既有脚本 | 37/50 | 41/50 | 40/50 | 21/50 |
| 其中的五项业务脚本 | 5/5 | 2/5 | 2/5 | 1/5 |

Linux amd64，Go 1.27.5，PHP 8.5.4。表中按各项中位耗时计数。既有脚本包含可合并计算的整数循环。六组复杂示例的热调用耗时仍为 PHP CLI 的 3.12 至 8.00 倍。结果适用于这些输入，部署前请复测自己的负载。

[实测明细、慢项和原始数据](docs/SHOWCASE_BENCH.md) · [复测命令](docs/BENCHMARKING.md) · [优化条件](docs/OPTIMIZER.md)

## 更多示例与文档

- [模块示例](examples/modules/main.go)用 `require_once` 加载类和枚举，Go 逐条读取生成器。运行 `go run ./examples/modules`。
- [加密示例](examples/opcode/main.go)将模块编译、加密并重新加载，再绑定 Go 函数。运行 `go run ./examples/opcode`。
- [文档索引](docs/README.md) · [限制与错误](docs/OPERATIONS.md) · [验证记录](docs/TESTING.md) · [贡献指南](CONTRIBUTING.md) · [安全说明](SECURITY.md)
