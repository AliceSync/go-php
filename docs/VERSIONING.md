# Go 模块发布速查

模块版本由 Git 标签确定。下方以目标版本 `v0.2.0` 为例，执行前完成[发布检查](RELEASING.md)。如需候选版可先用 `v0.2.0-rc.1`，正式版不加后缀。已公开的标签不可复用。[Go 版本选择规则](https://go.dev/ref/mod#version-queries)

```bash
version=v0.2.0
git push origin main &&
git tag -a "$version" -m "go-php $version" &&
git push origin "refs/tags/$version" &&
GOPROXY=https://proxy.golang.org go list -m "github.com/AliceSync/go-php@$version"
```
