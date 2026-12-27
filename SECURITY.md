# Security and privacy

IPA Uploader handles locally selected iOS archives and Apple API credentials. Use an appropriate, least-privilege App Store Connect key and retain control of the source IPA and key files.

Do not post actual credentials, identifying logs, signed URLs, private IPA files, or a working exploit with secrets in a public issue. After the repository is published, report sensitive defects privately through the repository's security reporting option if enabled. Otherwise, ask the maintainer for an appropriate private reporting channel without disclosing details publicly.

## Validation limitations

The current checks are structural, not Apple's full signature or server-side verification. Windows native behavior, Authenticode signature, and an authorized real upload remain separate validation steps. If an upload response is ambiguous, reconcile the original upload before a possible retry.

Only use test credentials for offline fixtures. Never upload another developer's app or use another developer's account without authorization. Do not reduce operating-system security settings to run a preview.
