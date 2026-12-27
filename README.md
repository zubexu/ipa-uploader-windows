[English README](README.en.md)

本项目以 [MIT License](LICENSE) 许可发布自有代码；第三方许可见 [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt)。源码及 Windows 二进制预览版均已公开。新版二进制仍属预览版，请按 [BUILD.md](BUILD.md) 自行构建或使用下方预览版。

> 1.1.3 新增等待上传空任务的只读核对和显式安全接续；保留个人密钥 12 位兼容性及 IPA 图标。1.1.0 已通过实体 Windows x64 启动、文件选择与开发签名拦截；新版仍需实体复测，真实 Apple 上传以及 Authenticode 签名仍待验收。见 [验收记录](VALIDATION.md)。

# IPA 上传助手 1.1.3

适用于 Windows 10 / 11 的 64 位电脑。将已用 App Store 分发方式签名的 iOS IPA 上传至 App Store Connect。工具不改签、不自动分发给测试人员、不提交审核、不发布。

需要在 Windows 上处理 IPA 重签名或 USB 安装？可查看独立项目 [IPA Signer for Windows](https://github.com/zubexu/ipa-signer-windows)。请使用合法授权的证书和描述文件；该项目尚未完成实体 Windows 真机验收，不等同于本上传工具的功能。

## 界面预览 / UI Preview

选择 IPA 文件、配置 App Store Connect API 密钥并开始上传，一屏完成。

[![IPA 上传助手 1.1.0 主界面](docs/screenshots/uploader-main.png)](docs/screenshots/uploader-main.png)

*图示为 1.1.0 实际界面的离线模拟测试截图，展示未输入真实 IPA 或密钥的初始状态；不是实体 Windows 或真实 App Store Connect 上传验收。点击可查看原尺寸。*

## Windows 下载（预览版）

[全部下载（GitHub Releases）](https://github.com/zubexu/ipa-uploader-windows/releases/tag/v1.1.3-windows-preview)

| Windows 架构 | 便携 ZIP（推荐，含说明和许可） | 直接下载 EXE |
| --- | --- | --- |
| x64（Intel / AMD） | [下载 ZIP](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/IPA-Uploader-1.1.3-Windows-x64-preview.zip) | [下载 EXE](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/IPA-Uploader-1.1.3-Windows-x64.exe) |
| ARM64 | [下载 ZIP](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/IPA-Uploader-1.1.3-Windows-ARM64-preview.zip) | [下载 EXE](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/IPA-Uploader-1.1.3-Windows-ARM64.exe) |

[SHA-256 校验清单](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/SHA256SUMS.txt) · [MIT 许可](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/LICENSE.txt) · [第三方许可](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/THIRD-PARTY-NOTICES.txt)

发布 EXE 是 macOS 交叉编译产物；Windows CI 原生构建的哈希可能不同。1.1.3 的实体 Windows 运行及 Apple 真实上传尚待验收。未签 Windows Authenticode，请核验来源并保留系统安全防护。

[旧版 1.1.0 下载](https://github.com/zubexu/ipa-uploader-windows/releases/tag/v1.1.0-windows-preview)

## 首次使用

1. Intel、AMD 电脑下载 Windows-x64，Windows on ARM 电脑下载 Windows-ARM64。可在“设置 → 系统 → 系统信息”查看系统类型。先对照同版本的 SHA256 清单核验压缩包，再解压到本机新目录，保留旧版。
2. 双击目录中唯一的 IPA-Uploader 开头的 EXE。程序以普通用户权限启动，在默认浏览器里打开 127.0.0.1 随机端口的本机界面。建议使用新版 Edge 或 Chrome。无需安装 Go、Python、iTunes 或额外运行库。本版 EXE 没有 Authenticode 数字签名，系统可能提示未知发布者。请按组织安全策略核验来源，勿关闭系统防护。
3. 在“选择 IPA 文件”中选包，也可以粘贴完整路径，或把 IPA 拖到 EXE 图标上打开。核对应用图标（可解析时显示）、包名、版本、构建号和分发类型。请用面向 App Store Connect 导出的发布包。用于指定 UDID 安装的 Ad Hoc 包、开发包和企业包均不适用。
4. 目标 App 应已在 App Store Connect 中建立同包名记录，所用密钥要有此 App 的上传权限。选择 API 私钥后核对页面显示的 Key ID（团队通常 10 位，个人通常 12 位，兼容 10 位个人密钥）。只有团队密钥需要填写带连字符的 36 位 Issuer ID。它与 Team ID 不同。
5. 点击“测试连接”检查读取权限与 App 匹配。成功后再点“一键上传”。连接测试无法证明有写入权限。上传途中请保持工具运行、网络连通，避免移动或修改文件。
6. 等待苹果处理结果。可通过“查看构建版本”前往 TestFlight 核实。完成后点右上角“退出”。若直接关闭标签页，正在执行的任务可能继续运行。没有活动任务、文件框及页面请求约四分钟后，程序自动退出。

## 获取 App Store Connect API 密钥

首次使用需要 App Store Connect API 密钥，而非 Apple Developer 网站的推送密钥、开发证书或 .p12。

1. 登录 [App Store Connect](https://appstoreconnect.apple.com/)。
2. 若「编辑个人资料」中没有个人 API 密钥入口，先前往 [用户和访问 → 集成 → App Store Connect API](https://appstoreconnect.apple.com/access/integrations/api)。如果显示「请求访问」，由账户持有人阅读并同意 Apple 的条款，提交 API 访问请求，等待获批。
3. 获批后，个人密钥：点击右上角姓名 → 编辑个人资料 → Individual API Key（个人 API 密钥）→ 生成并下载。记录对应 Key ID（例如 ApiKey_ 后的 12 位），在本工具选「个人」，无需 Issuer ID。若仍无入口，请确认用户具有生成个人 API 密钥的权限。
4. 团队密钥：在上述集成页的团队密钥（Team Keys）创建具备上传所需权限的密钥，记录 Key ID、Issuer ID，并选择本工具的「团队」模式。
5. 私钥 `.p8` 仅可下载一次，保存在受保护的本地目录；不要发给他人、提交 GitHub 或公开截图。已有密钥不应随意撤销；若丢失或泄露，请依据 Apple 指南处理。

[Apple 官方 API 密钥指引](https://developer.apple.com/help/app-store-connect/get-started/app-store-connect-api/) · [上传构建版本的角色要求](https://developer.apple.com/help/app-store-connect/manage-builds/upload-builds/)

## 密钥和本地记录

- 团队密钥来自 [用户和访问 → 集成](https://appstoreconnect.apple.com/access/integrations/api)。个人密钥来自个人资料页，界面请选择“个人”。两者均需对应的 App Store Connect API 私钥。签名用的 .p12、描述文件、推送密钥和 Apple 账户密码均不能替代。
- 只选择文件或粘贴文件路径。请勿粘贴私钥内容。软件读取本机 .p8 生成短时令牌，私钥原文不会发给浏览器或上传。密钥文件和 IPA 应位于受信任的本地普通目录。网络盘、链接、设备路径、在线占位文件可能被拒绝，请先复制到本地。
- “本次记住”仅在当前程序内存中保留密钥类型、ID 和路径。点“清除”可清空本次配置，原始文件保留。退出程序后需重新选取密钥。浏览器标签页的 sessionStorage 只用于本机页面会话，不存 Apple JWT。请勿分享本机启动链接、含路径的截图或浏览器调试记录。
- 本版不读取、覆盖或删除 1.0.0 留下的 IPAUploader\settings.json。使用过旧版“保存配置”的电脑可能仍保留旧的 ID 和路径。
- 默认在 %LOCALAPPDATA%\IPAUploader\receipts-v1 保存任务与文件 ID、SHA-256 指纹、分片计划摘要、已确认字节位置和阶段。若本地应用数据变量缺失，回退到当前用户的应用配置目录。记录不包含私钥、密钥路径、文件原名、JWT 或签名上传链接。请保管好当前 Windows 用户目录，不要跨电脑复制、编辑或通过删除记录强行重传。
- 退出后可删除解压目录以卸载。确认所有任务已结束并且无需接续后，可按需清理本版接续目录。卸载不影响 Apple 端记录。

## 中断后怎么继续

在原电脑和原 Windows 用户下重新选择同名、内容相同的 IPA，再选 API 密钥，点击“仅查状态”或“重新核对”。核对会读取本地文件和 Apple 记录，不会新建任务或发送文件。只在出现“继续原任务”后点击接续。软件跳过已收到成功响应且分片边界一致的部分，未确认分片可能从头重发。

| 界面或错误 | 应采取的操作 |
| --- | --- |
| 已发送 100% | 查看“已确认”和后续状态。传输完成后仍需等待校验及苹果处理。 |
| 等待苹果处理 | 可以“停止等待”，这不会撤销苹果已接收的任务。稍后重新核对。 |
| 上传完成 | 请读详细说明。仅当返回 VALID 时才确认构建有效。未返回可用状态时去 TestFlight 核实。 |
| 上传已取消、连接中断 | 点“重新连接”回到仍在运行的任务，或按上面的步骤重新核对。 |
| 等待核对、同版本已有任务 | 不要换机连点上传。若创建或确认结果不明，先查 App Store Connect。无法核实任务归属时不接管，必要时重新导出新构建号。 |
| HTTP 401 / 403 | 检查系统时间、密钥类型、密钥是否有效、两个 ID 和目标 App 权限，再核对任务。对于分片地址失效，先核对原任务。 |
| HTTP 429、5xx、超时 | 等待服务恢复或限流期结束，确认代理及 HTTPS 访问正常后再核对。创建和确认请求不会自动重复提交。 |
| 苹果处理失败、INVALID | 打开 App Store Connect 核对详细原因，修复发布包并重新导出。 |
| 接续记录不可用 | 检查本地磁盘空间和目录权限。不要用重命名 IPA 或手工改记录绕开检查。 |

## 预检范围

本机检查 ZIP 目录、关键文件、Info.plist、描述文件、主应用 arm64 真机程序及其签名结构。缺少描述文件或大程序的签名区超出读取范围时，请核实警告后再决定是否继续。结构检查无法证明证书链、签名、所有扩展或所有资源有效，最终以 Apple 的校验结果为准。

本地保护上限为 IPA 16 GiB、中央目录 64 MiB、25 万个条目、声明解压总量 64 GiB。超限或非标准结构可能导致预检拒绝。以上数值仅适用于本工具。更多信息见 [Apple 上传指南](https://developer.apple.com/cn/help/app-store-connect/manage-builds/upload-builds/) 和随包 THIRD-PARTY-NOTICES.txt。

### 已存在但未上传的任务

若检测到同构建号任务，先点击「重新核对」。只有 Apple 返回等待上传且完整文件列表为空、本机没有冲突的接续记录时，才会出现「确认接续空任务」。核对任务 ID，确保其他设备没有在上传，再确认继续。不会删除旧任务或接管已登记文件。
