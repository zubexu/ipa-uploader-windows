# Validation / 验收记录

## Source preview 1.1.0 — 2026-12-27

The public source preview is unchanged in its application code from the initial tag `v1.1.0-preview`. The two subsequent commits add CI validation only.

- Initial native Windows matrix: [run 52045779632](https://github.com/zubexu/ipa-uploader-windows/actions/runs/52045779632), commit `c0b569aa1f67d75d674acbb979b3dcf53cc30f79`.
- Matrix with standalone native executable startup smoke: [run 52046210000](https://github.com/zubexu/ipa-uploader-windows/actions/runs/52046210000), commit `21215e63c8b72da8c98c4cac6b82c7513179f4ac`.

| Validation | Windows x64 hosted VM | Windows ARM64 hosted VM |
|---|---|---|
| Native runner architecture verified | amd64 | arm64 |
| Offline Go regression (tests/subtests) | PASS | PASS |
| Go vet, native executable build | PASS | PASS |
| Native file dialogs: IPA select/cancel, .p8 select/cancel | 4/4 PASS | 4/4 PASS |
| Standalone GUI executable startup and local service | PASS | PASS |
| Browser integration using synthetic Go TestPreview harness | PASS | Not run (x64 only) |

The standalone executable smoke launched the native-built GUI executable with a harmless invalid IPA in a Chinese-character path, verified that its own loopback listener served the local HTML, and confirmed that an API POST without a session token returned 403. This does **not** observe the actual default browser window, authenticated invalid-IPA preflight through the production app UI, or install a real app.

Both runs passed on GitHub-hosted Windows virtual machines, not consumer physical PCs. The x64 build and ARM64 build hashes were consistent between the two CI runs respectively. No previously packaged cross-compiled binary is claimed bit-identical to these native CI builds.

### Not yet verified

- Launch and end-to-end interaction from a distributed ZIP on a physical Windows 10/11 desktop, including SmartScreen behavior and DPI scaling.
- Native ARM64 browser integration (excluded by the current CI matrix).
- A real App Store Connect upload, provisioning/signature acceptance by Apple, or TestFlight visibility.
- Authenticode signing of a distributed Windows executable.

No real Apple account, private key, production IPA, Apple upload or App Review submission was involved. The initial source preview remains source-only.

中文：双架构 Windows 虚拟机离线回归、原生文件选择框、编译及本机 EXE 启动均通过；x64 还通过合成数据的浏览器流程模拟。实体 Windows 电脑、实际分发 ZIP、ARM64 浏览器流程、真实 Apple 上传和 Windows 数字签名独立待验收。详见上述可公开查验的流水线。

## Separate Windows binary pre-release — 2026-12-27

[Windows binary preview](https://github.com/zubexu/ipa-uploader-windows/releases/tag/v1.1.0-windows-preview) publishes the original reproducible macOS-cross-built x64 and ARM64 executables. Both executables were recovered from the original distributions after ZIP CRC, PE architecture, SHA-256 and a targeted sensitive-marker scan; 63 build/runtime/test inputs match the public source byte-for-byte. Repackaged ZIPs include the exact original executables, MIT license, third-party notices, usage notes and updated checksums.

GitHub's SHA-256 digests for all eight assets matched the local release files. Native CI builds are hash-distinct from these executables, and no physical Windows or actual Apple upload test has been added. The prerelease is not a production acceptance claim.

## 1.1.2 — Individual API key compatibility

- Offline Go regression, go vet and Chromium integration passed on macOS Intel using synthetic keys. Individual ApiKey_ 12-character filename inference, personal mode, connection simulation, and rejection of incorrect IDs covered; team 10-character flow retained.
- The 1.1.1 local icon decoder remains unchanged, and synthetic icon UI test passes.
- Both Windows architectures cross-built. New native CI and physical-host retesting, genuine Apple authentication and upload, and Authenticode signing remain pending. No owner credentials are included.

## 1.1.3 — Empty reservation recovery

- Local offline Go tests and vet passed. Browser tests passed for original upload/recovery and the pre-existing empty reservation case (check, reject confirmation, confirm, transfer, VALID); no live Apple account used.
- An explicit action must match the last checked reservation ID. Refuses changed ID, non-awaiting state, nonempty or incomplete file list, and conflicting local receipt. No deletion or automatic duplicate creation.
- Native CI and real Apple upload still pending.
