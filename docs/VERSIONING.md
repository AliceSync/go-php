# Go 模块发布速查

[Go 版本选择规则](https://go.dev/ref/mod#version-queries)

```bash
version=v0.1.0
git push origin main &&
git tag -a "$version" -m "go-php $version" &&
git push origin "refs/tags/$version" &&
GOPROXY=https://proxy.golang.org go list -m "github.com/AliceSync/go-php@$version"
```
