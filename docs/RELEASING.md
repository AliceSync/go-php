# 发布 Go 模块

模块路径为 `github.com/AliceSync/go-php`，Go 包名为 `php`。`go.mod` 在仓库根目录，`pool` 和 `cmd/gophp` 随同一个标签发布。Go 通过公开仓库的版本标签获取源码，无需上传压缩包、申请发布账号或创建 GitHub Release。[Go 模块发布流程](https://go.dev/doc/modules/publishing)

## 选择版本

本文用 `v0.1.0` 演示第一次发布。如何选择版本号、何时使用 `-rc`，见[发布速查](VERSIONING.md)。`v0` 和 `v1` 沿用当前模块路径。从 `v2` 开始，模块路径和项目内导入路径都要带相应主版本后缀，例如 `github.com/AliceSync/go-php/v2`。[Go 版本号规则](https://go.dev/doc/modules/version-numbers)

## 检查候选提交

在仓库根目录运行。普通构建只用标准库，`go mod tidy` 后没有 `go.sum` 是正常情况。这里将离线变量限制在子 shell，避免影响后续获取公开版本。

```bash
(
  set -eu
  export GOWORK=off GOTOOLCHAIN=local GOPROXY=off
  go mod tidy
  go test -count=1 ./...
  bash scripts/test.sh check
  git diff --check
  git status --short --untracked-files=all
  test -z "$(git ls-files -- .phpt-cache .bench)"
)
```

本版要求 Go 1.26 或更新版本。若对外提供 SIMD 构建，另用 `GOEXPERIMENT=simd bash scripts/test.sh check` 测试。发布时要告知调用者以下变化。

- 新增内建函数、类与常量可能与原有注册冲突，见[迁移说明](TEXT_JSON.md)。
- `pool.Probe` 增加 `Session` 字段。旧式无字段名的复合字面量要改为[带字段名写法](SESSION.md)。
- 部署新脚本前先更新加载器。旧版无法加载带新指令或交集类型标志的[字节码](OPCODE.md)。单个生成器作为末尾展开参数时，旧版可能加载成功但在执行时抛 `TypeError`。

按[测试指南](TESTING.md)在受信的本机工具链上运行竞态检测和原生对照。审核新增文件、示例和测试数据，确认没有密钥或本机缓存。提交准备发布的修改，检查 `git log -1` 指向预期提交。

## 推送版本

以下命令会公开发布。先检查 `origin` 为项目仓库，远端不存在同名标签。示例从本地 `main` 的干净工作树发布。

```bash
git remote get-url origin
git ls-remote --tags origin refs/tags/v0.1.0
```

确认第二条命令查询成功且没有输出后执行。

```bash
(
  set -eu
  test "$(git branch --show-current)" = main
  test -z "$(git status --porcelain)"
  commit=$(git rev-parse HEAD)
  git push origin main
  git tag -a v0.1.0 "$commit" -m "go-php v0.1.0"
  git push origin refs/tags/v0.1.0
)
```

如标签已经在本地创建，仅最后一步失败，核对 `git show v0.1.0` 后重试标签推送。已公开版本可能被代理和校验数据库长期记录，不要移动、覆盖或重用标签。修复用新版本，例如 `v0.1.1`。[版本维护](https://go.dev/doc/modules/managing-source)

## 验证公开下载

从新目录请求指定版本，避免工作区或本地 `replace` 影响。以下命令会访问 Go 公共代理，保留 Go 默认的校验设置。若之前在当前终端全局设置了 `GOPROXY=off`，请打开新终端。

```bash
(
  set -eu
  work=$(mktemp -d)
  cd "$work"
  export GOWORK=off GOPROXY=https://proxy.golang.org
  go mod init example.org/check
  go list -m github.com/AliceSync/go-php@v0.1.0
  go get github.com/AliceSync/go-php@v0.1.0
  go mod verify
  go build github.com/AliceSync/go-php github.com/AliceSync/go-php/pool
)
```

`go list` 应返回 `github.com/AliceSync/go-php v0.1.0`。若代理暂时找不到版本，先确认仓库公开、标签可见、标签中的 `go.mod` 路径和大小写正确，再稍后重试。文档可在 [pkg.go.dev](https://pkg.go.dev/github.com/AliceSync/go-php) 查看，收录可能有延迟。[收录与许可说明](https://pkg.go.dev/about)

## 下游项目安装

在已有 Go 模块内运行 `go get github.com/AliceSync/go-php@v0.1.0`，参考[嵌入示例](../example_test.go)和[虚拟机池](../pool/example_test.go)。只需要打包工具时运行 `go install github.com/AliceSync/go-php/cmd/gophp@v0.1.0`。以上版本号须替换为实际发布的标签。
