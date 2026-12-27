# IPA Uploader for Windows

An independent desktop upload assistant for developers who already have an App Store distribution-signed iOS IPA and want to submit its binary to **App Store Connect** from a Windows workstation using Apple's Build Uploads API.

[中文使用说明](README.md) · [Build and offline QA (中文)](BUILD.md) · [Changelog](CHANGELOG.md)

> **1.1.3 preview:** adds read-only empty-reservation inspection and explicit continuation, retaining individual key support and IPA icon preview. The previous 1.1.0 distribution passed physical Windows x64 launch, file picking and development-signature rejection. This new version still needs physical-host retesting. Actual App Store Connect upload and Authenticode signing remain unverified. See [validation evidence](VALIDATION.md).

## UI preview

[![IPA Uploader 1.1.0 main interface](docs/screenshots/uploader-main.png)](docs/screenshots/uploader-main.png)

*Actual frontend from the v1.1.0 offline browser demonstration. No real IPA or key is selected; not evidence of physical Windows or live App Store Connect upload validation. Click for full size.*

## What it does

- Inspect the IPA archive, bundle identifier, version, build number, device architecture, signing structures, and provisioning metadata; the checks are structural and are **not** a substitute for Apple's signature validation.
- Use a local browser interface and an App Store Connect API key; keep the private key on the user's machine and avoid recording the raw key, JWT, or signed upload links in logs.
- Track transfer and Apple-side processing as separate stages, reconcile existing upload IDs before ambiguous retries, and handle supported resumptions.
- Prevent accidental duplicate submissions within the tool's defined local scope; other machines, Windows sessions, and upload tools are not covered by that lock.
- Use a vendored Go dependency and provide reproducible-build and offline QA instructions.

The application does not build, sign, resign, submit for review, release, or distribute apps to testers. An IPA must be prepared separately using the appropriate Apple tooling and the user must have the applicable App Store Connect permissions.

## Windows downloads (pre-release)

[All release assets](https://github.com/zubexu/ipa-uploader-windows/releases/tag/v1.1.3-windows-preview)

| Windows architecture | Portable ZIP (recommended; includes licenses) | Standalone EXE |
| --- | --- | --- |
| x64 (Intel / AMD) | [Download ZIP](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/IPA-Uploader-1.1.3-Windows-x64-preview.zip) | [Download EXE](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/IPA-Uploader-1.1.3-Windows-x64.exe) |
| ARM64 | [Download ZIP](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/IPA-Uploader-1.1.3-Windows-ARM64-preview.zip) | [Download EXE](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/IPA-Uploader-1.1.3-Windows-ARM64.exe) |

[SHA-256 checksums](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/SHA256SUMS.txt) · [MIT license](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/LICENSE.txt) · [Third-party notices](https://github.com/zubexu/ipa-uploader-windows/releases/download/v1.1.3-windows-preview/THIRD-PARTY-NOTICES.txt)

The distribution binaries are macOS cross-builds and may differ in hash from native CI builds. Physical-host testing of 1.1.3, actual Apple upload, and Authenticode signing remain unverified. Verify origin and hash and keep Windows protections enabled.

[Previous release 1.1.0](https://github.com/zubexu/ipa-uploader-windows/releases/tag/v1.1.0-windows-preview)

## Build and test

The source and a separate Windows binary preview are available. Build your own executable using the documented commands below.

See [BUILD.md](BUILD.md). The previously verified builds used Go 1.26.12 with the vendored dependency. On a supported Go host, run:

```sh
GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false go test -mod=vendor ./...
GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false go vet -mod=vendor ./...
```

The prior validation included 177 passing offline tests and subtests, race detection, browser smoke tests against synthetic inputs, and byte-identical Windows x64/ARM64 rebuilds. These are historical results, not a live Apple upload claim.

## Obtain an App Store Connect API key

An App Store Connect API key is required, not an Apple Developer push key, development certificate, or .p12.

1. Sign in to [App Store Connect](https://appstoreconnect.apple.com/).
2. If your profile has no Individual API Key section, open [Users and Access → Integrations → App Store Connect API](https://appstoreconnect.apple.com/access/integrations/api). When **Request Access** appears, the Account Holder must review and accept Apple's terms, submit the request, and wait for approval.
3. After approval, for an individual key, open the account menu → Edit Profile → Individual API Key, generate and download the key, and record its Key ID (typically 12 characters, e.g. after ApiKey_; 10-character individual IDs remain supported). Select **Individual** in the uploader; no Issuer ID is needed. If the option is still absent, check the user's permission to generate individual keys.
4. For a team key, use Team Keys in Integrations; select a role with the required upload permissions, record Key ID and Issuer ID, and choose **Team** in the uploader.
5. Apple permits downloading each private `.p8` key only once. Store it securely, never share it or commit it. Do not revoke an existing key indiscriminately; follow Apple's guidance if a key is lost or compromised.

[Apple's API key guide](https://developer.apple.com/help/app-store-connect/get-started/app-store-connect-api/) · [Build upload role requirements](https://developer.apple.com/help/app-store-connect/manage-builds/upload-builds/)

## Before running

Use a dedicated, appropriately authorized Apple API key and a trusted local IPA path. Never paste or attach private keys, production IPA files, certificates, JWTs, signed URLs, or account identifiers in public issue reports. For offline development, use generated synthetic keys and mock services. Review [SECURITY.md](SECURITY.md).

This is an independent project, not affiliated with or endorsed by Apple. Apple, App Store Connect, and TestFlight are referenced solely to describe compatibility. See [Apple's Build Uploads API](https://developer.apple.com/documentation/appstoreconnectapi/build-uploads) and [upload help](https://developer.apple.com/help/app-store-connect/manage-builds/upload-builds/).

Project-authored source is licensed under the MIT License; bundled third-party components retain their respective licenses. Third-party notices are retained in [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt).

### Existing empty upload reservation

Recheck first. Explicit continuation is available only for a uniquely identified AWAITING_UPLOAD reservation with a complete empty file list and no conflicting local receipt. Verify the displayed ID, stop any other uploader, and confirm. No deletion or takeover of already registered files.
