# IPA Uploader for Windows

An independent desktop upload assistant for developers who already have an App Store distribution-signed iOS IPA and want to submit its binary to **App Store Connect** from a Windows workstation using Apple's Build Uploads API.

[中文使用说明](README.md) · [Build and offline QA (中文)](BUILD.md) · [Changelog](CHANGELOG.md)

> **1.1.0 preview status:** native Windows x64 and ARM64 hosted-VM offline tests, builds, file-dialog QA and standalone executable startup smoke passed. x64 synthetic browser integration passed. Physical desktop ZIP validation, ARM64 browser integration, actual App Store Connect upload and Authenticode signing remain unverified. See [validation evidence](VALIDATION.md). Do not treat the preview as a proven production uploader.

## What it does

- Inspect the IPA archive, bundle identifier, version, build number, device architecture, signing structures, and provisioning metadata; the checks are structural and are **not** a substitute for Apple's signature validation.
- Use a local browser interface and an App Store Connect API key; keep the private key on the user's machine and avoid recording the raw key, JWT, or signed upload links in logs.
- Track transfer and Apple-side processing as separate stages, reconcile existing upload IDs before ambiguous retries, and handle supported resumptions.
- Prevent accidental duplicate submissions within the tool's defined local scope; other machines, Windows sessions, and upload tools are not covered by that lock.
- Use a vendored Go dependency and provide reproducible-build and offline QA instructions.

The application does not build, sign, resign, submit for review, release, or distribute apps to testers. An IPA must be prepared separately using the appropriate Apple tooling and the user must have the applicable App Store Connect permissions.

## Build and test

This initial public preview provides source code. Build your own Windows executable using the documented commands; no tested Windows binary download is published here yet.

See [BUILD.md](BUILD.md). The previously verified builds used Go 1.26.12 with the vendored dependency. On a supported Go host, run:

```sh
GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false go test -mod=vendor ./...
GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false go vet -mod=vendor ./...
```

The prior validation included 177 passing offline tests and subtests, race detection, browser smoke tests against synthetic inputs, and byte-identical Windows x64/ARM64 rebuilds. These are historical results, not a live Apple upload claim.

## Before running

Use a dedicated, appropriately authorized Apple API key and a trusted local IPA path. Never paste or attach private keys, production IPA files, certificates, JWTs, signed URLs, or account identifiers in public issue reports. For offline development, use generated synthetic keys and mock services. Review [SECURITY.md](SECURITY.md).

This is an independent project, not affiliated with or endorsed by Apple. Apple, App Store Connect, and TestFlight are referenced solely to describe compatibility. See [Apple's Build Uploads API](https://developer.apple.com/documentation/appstoreconnectapi/build-uploads) and [upload help](https://developer.apple.com/help/app-store-connect/manage-builds/upload-builds/).

Project-authored source is licensed under the MIT License; bundled third-party components retain their respective licenses. Third-party notices are retained in [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt).
