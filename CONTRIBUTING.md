# Contributing

Thanks for considering a contribution to IPA Uploader. Please focus on reproducible, independently testable improvements.

- For bug reports, include program version, Windows architecture/version, browser, observed behavior and expected behavior. Use only sanitized logs and synthetic or redistributable test fixtures. Never attach keys, signing certificates, JWTs, signed URLs, real production IPA files, or anything identifying an Apple account.
- For a proposed fix, include a regression test where possible; run the vendored Go tests and vet described in BUILD.md. Windows-specific changes should also be checked on a real Windows machine using qa_windows.
- Upload and retry changes must distinguish transfer progress from Apple's server-side processing, reconcile ambiguous results instead of creating duplicate uploads, and explicitly document limitations. No real App Store Connect uploads are required for a PR; use mocks for public testing.
- Keep unrelated formatting changes out of the PR and preserve third-party notices.
- If you discover a possible security issue, follow SECURITY.md rather than opening a public issue containing sensitive information.
