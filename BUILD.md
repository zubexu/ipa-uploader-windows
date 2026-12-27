# IPA Uploader 1.1.1 构建与离线验收

发行构建使用 Go 1.26.12、darwin/amd64 主机、CGO 关闭、默认 GOAMD64 与 GOARM64。使用源码包内的 vendor 目录和两个 .syso。正式发行程序不需要 Node、Playwright、Python 或额外 DLL。请在解压的源码根目录执行，避免将输出覆盖到旧版目录。

## PowerShell 构建

新开一个 PowerShell 窗口，并先在本机安装同版本 Go。在原生系统上先执行普通测试，再设置交叉编译目标。构建阶段无需网络。以下命令仅修改本窗口的变量。

```powershell
$env:GOTOOLCHAIN = "local"
$env:GOPROXY = "off"
$env:GOFLAGS = "-buildvcs=false"
go version
go test -count=1 -mod=vendor -cover ./...
if ($LASTEXITCODE) { throw "test failed" }
go vet -mod=vendor ./...
if ($LASTEXITCODE) { throw "vet failed" }
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
foreach ($a in @("amd64","arm64")) {
    $env:GOARCH = $a
    $tag = if ($a -eq "amd64") { "x64" } else { "ARM64" }
    go vet -mod=vendor ./...
    if ($LASTEXITCODE) { throw "vet failed" }
    go build -mod=vendor -trimpath -buildvcs=false -ldflags="-s -w -H=windowsgui -buildid=" -o "IPA-Uploader-$tag.exe" .
    if ($LASTEXITCODE) { throw "build failed" }
    Get-FileHash -Algorithm SHA256 "IPA-Uploader-$tag.exe"
}
```

## 可直接复现的 POSIX 命令

使用 bash，在未设置目标平台的终端中执行。竞态检测需要主机支持 race 和 C 编译工具。若只需生成正式版，可略去 QA 内层循环。

```bash
set -eu
export GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false
go test -mod=vendor -count=1 -cover ./...
go test -mod=vendor -race -count=3 -shuffle=on -timeout=180s ./...
go vet -mod=vendor ./...
export CGO_ENABLED=0 GOOS=windows
for arch in amd64 arm64; do
  export GOARCH="$arch"
  tag=x64
  if [ "$arch" = arm64 ]; then tag=ARM64; fi
  go vet -buildvcs=false -mod=vendor ./...
  go test -mod=vendor -buildvcs=false -c -o /dev/null ./...
  mkdir -p "out/$tag"
  go build -mod=vendor -trimpath -buildvcs=false -ldflags="-s -w -H=windowsgui -buildid=" -o "out/IPA-Uploader-$tag.exe" .
  for name in ipa asc core desktop qa_windows; do
    pkg="./internal/$name"
    if [ "$name" = core ]; then pkg=.; fi
    if [ "$name" = qa_windows ]; then pkg=./qa_windows; fi
    go test -c -buildvcs=false -mod=vendor -trimpath -ldflags="-s -w -buildid=" -o "out/$tag/$name.exe" "$pkg"
  done
  cp qa_windows/Run-Offline-QA.cmd "out/$tag/"
done
shasum -a 256 out/*.exe
```

正式 EXE 中的 1.1.1.0 版本、图标、普通权限清单、长路径和 PerMonitorV2 来自 rsrc_windows_amd64.syso 与 rsrc_windows_arm64.syso。只在修改资源时才需重建。请在原生主机环境准备好 github.com/tc-hib/go-winres v0.3.3 及依赖缓存，然后运行 `go run ./winres/generate.go`。该命令会重写图标和两份资源，缺少缓存时需要另外获取该构建工具。随包许可见 web/licenses.txt。

## 浏览器交互回归

重新打开原生系统终端，清除交叉编译变量。QA 机需要 Node.js、本地安装的 Playwright 和 Chromium 内核浏览器。本次使用 Node 22.22.1 和 Playwright 1.66.1。可把 NODE_PATH 设为已安装 Playwright 的 node_modules 目录，把 QA_CHROME 设为 Chrome 或 Edge 可执行文件的完整路径。若省略 QA_CHROME，使用 Playwright 自带的本地 Chromium。QA_CAPTURE 可指向已存在的空目录保存快照。请勿输入真实数据。

```sh
node --check web/app.js
node --check qa/smoke.cjs
node qa/smoke.cjs
```

脚本会启用常规测试中跳过的 TestPreview，生成临时 P-256 测试密钥及合成 IPA，启动正式本机页面并拦截文件选择结果。Apple 和存储服务由内存 HTTP 模拟器接管，测试页对本机以外的浏览请求一律阻止。测试退出时清理临时文件。脚本不随正式 EXE 分发。

Windows 原生文件框自动化单独见 qa_windows/README.md。跨编译、模拟状态或文件框测试均不能证明真实 App Store Connect 验收通过。
