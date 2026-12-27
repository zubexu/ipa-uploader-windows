# Windows 离线验收包 1.1.0

下载 Offline-QA 压缩包后核对外部 SHA256，完整解压。使用与 Windows 系统匹配的 x64 或 ARM64 目录，在断网测试桌面双击 Run-Offline-QA.cmd。直接运行本包无需安装 Go 或登录 Apple。它与正式程序分开提供，程序均未做 Authenticode 签名。请按组织策略核验来源，无需管理员权限，不要关闭安全防护。

脚本依次运行 ipa、asc、core、desktop、qa_windows 五组测试。前三组在临时目录和内存中使用合成数据，覆盖归档预检、上传协议、故障接续和并发启动。后两组执行文件路径、长路径、文件写保护、跨进程任务锁和原生文件框测试。每组超时 90 秒，遇到失败会停止。浏览器 Playwright 回归另见源码 BUILD.md。

请分别记录架构、Windows 版本、各组 PASS / FAIL 和任何 SKIP。不能创建符号链接时，单项可能跳过，不需要更改系统策略。不要提供真实密钥或 IPA，也不要把模拟成功视作 Apple 接收。若要保留记录，请先检查是否包含测试用户目录等本机信息。

## Windows 原生文件框离线验收

此项测试需要 Windows 10 或 11 交互式桌面。它调用与“选择 IPA 文件”和私钥“浏览”按钮相同的 Go 入口 `desktop.Pick`，自动选择包含中文和空格的临时文件，并分别测试两个窗口的取消操作。文件只含固定测试文字，无法用于签名或上传。测试不会调用 Apple 接口，不使用系统剪贴板，也不会向全局桌面发送键盘或鼠标操作。

建议在空白的 Windows 测试用户会话中运行，并断开外网。打开文件框时不要手动操作。系统文件框会使用 Windows 自己的目录和视图偏好。脚本仅向本次测试线程创建、进程及标题均匹配的文件框发送消息。系统界面策略或第三方 Shell 扩展可能导致操作失败，届时请记录系统版本、架构和失败的子测试。

## 直接在 Windows 上运行

安装与 BUILD.md 一致的 Go 工具链，在源码根目录新开 PowerShell 执行。以下环境变量只影响当前进程。

```powershell
$env:GOTOOLCHAIN = "local"
$env:GOPROXY = "off"
$env:SHIPIPA_NATIVE_QA = "1"
go test -buildvcs=false -mod=vendor -count=1 -v -timeout 60s ./qa_windows
go test -buildvcs=false -mod=vendor -count=1 -v -timeout 60s ./internal/desktop
```

## 在其他机器编译后转到 Windows

也可以在已安装 Go 的构建机上从源码根目录交叉编译测试程序。以下是 POSIX shell 命令。

```sh
for arch in amd64 arm64; do
  GOOS=windows GOARCH="$arch" CGO_ENABLED=0 GOPROXY=off GOTOOLCHAIN=local go test -buildvcs=false -mod=vendor -trimpath -c -o "Picker-QA-$arch.exe" ./qa_windows
done
```

将对应测试程序复制到测试机。x64 机器运行下列命令，ARM64 机器将文件名中的 `amd64` 换成 `arm64`。

```powershell
$env:SHIPIPA_NATIVE_QA = "1"
.\Picker-QA-amd64.exe -test.v -test.timeout=60s -test.count=1
```

应看到 `ipa-select`、`ipa-cancel`、`p8-select`、`p8-cancel` 四项均为 PASS。出现 SKIP 或仅编译成功均不能计作通过。若 60 秒内无法完成，测试程序超时退出。此测试仅覆盖原生文件选择入口，浏览器启动、网页交互和 Apple 处理结果需要另行验收。测试程序不属于正式发行程序。
