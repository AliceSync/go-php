# 贡献指南

## 反馈问题

- 兼容性差异请附最小 PHP 片段、输入、预期值和实际值。注明 PHP 版本、是否开启 `strict_types`、使用的宿主绑定及运行限额。
- 性能问题请附 Go 版本、操作系统、CPU、`GOMAXPROCS`、基准命令与原始输出。说明是否包含编译、创建 VM、转换输入、超时和 I/O。[复测方法](docs/BENCHMARKING.md)
- 涉及越权、密钥、隔离失效等敏感信息时，使用[私密报告渠道](SECURITY.md)。

## 本地验证

在项目根目录运行 `go test ./...`，只需本地 Go。Linux 下可用以下脚本增加检查。

```sh
bash scripts/test.sh check
bash scripts/test.sh race
```

`race` 需要已安装的可信 C 编译器。首次核对外部用例时运行 `bash scripts/test.sh upstream`，随后可用 `bash scripts/test.sh offline` 复测。上游 PHPT 正文只进本地缓存。详见[数据边界、清单审核与原生对照](docs/TESTING.md)。

修改内置函数时，同步更新[签名](builtin_args.go)、[可执行示例](examples/builtins/catalog.go)和[行为用例](builtin_v2_test.go)。用 `go run ./examples/builtins -markdown > docs/BUILTINS.md` 生成手册，再按[测试指南](docs/TESTING.md#builtin-checks)核对示例、引用写回和错误类别。

修改文本路径时，先跑默认构建，再用 `GOEXPERIMENT=simd bash scripts/test.sh check`。在 amd64 上增加 `GODEBUG=cpu.avx2=off GOEXPERIMENT=simd go test -count=1 ./...`。向量加载不得越过切片边界，非法输入、尾部字符、取消和预算须有测试。见[字符串和 JSON 的原生对照](docs/TESTING.md#reference)。

修改[Web 示例](docs/WEB.md)时，用 `go test ./pool ./examples/web` 核对并发与计价。更改 `pricing.php` 后，审核差异和预期金额，再更新[原生对照](examples/web/native_test.go)中固定的 SHA-256。`go test -tags loopback -run '^TestLoopback$' -count=1 -v ./examples/web` 只在回环地址临时监听。

## 提交修改

1. 对改动的 Go 文件运行 `gofmt`。为 bug 提交可独立重现的回归用例。新增或改变语言行为时同步更新[兼容表](docs/COMPATIBILITY.md)。
2. 修改编译器或优化器时，核对开启和关闭优化后的值、类型、键序、输出、异常、回调顺序和预算中断点。参考[差分测试](differential_test.go)和[对象、生成器与异常对照](docs/DIFFERENTIAL.md)。改动自适应缓存时同时检查未启用、已预热、不同接收者和重置后的行为。
3. 修改二进制格式时，检查[固定格式测试](opcode_test.go)和[指令表](docs/INSTRUCTIONS.md)。改变既有指令含义或编码需明确版本兼容与迁移方式。
4. 性能结果应列出退化项并保留输入和原始样本。新测量写入本地 `.bench/`，审核后再更新[公开数据](docs/bench/)，避免把参与调优的数据当作未见样本。
5. 提交前检查差异，不包含密钥、私有脚本、采样文件、构建产物或真实业务数据。
