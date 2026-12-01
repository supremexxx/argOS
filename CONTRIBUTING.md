# Contributing

Project is in pre-development planning. Discuss substantial changes before implementing them. Use short-lived branches, conventional commits and pull requests. Link relevant specification and ADR; include scope, tests, compatibility, security/privacy impact and evidence. Never bypass checks or claim unrun tests passed. Keep dependencies pinned and review licenses. AI-assisted contributions follow the same standards. Use synthetic data only. Do not include credentials or personal data. DCO is proposed; contribution licensing awaits formal license adoption.

## Development standards

Code, comments, API text and commits are in English.

| Subject | Rule |
|---|---|
| Toolchains | Go from `core/go.mod`, Node from `.nvmrc`, a C compiler, OpenSSL and PostgreSQL server tools |
| Dependencies | Exact versions, committed lockfiles and `go.sum`; a new dependency is named in its pull request |
| Go | `gofmt`, `go vet`, `staticcheck`; contexts on I/O; bounded queues and goroutines; no panic on invalid input |
| JavaScript | `npm run lint` (ESLint recommended rules) |
| TypeScript | Strict compiler checks, including unused names |
| Errors | Stable public codes; causes that may quote user data are not returned or logged |
| Configuration | Validated at start; explicit defaults; secrets apart from settings |
| Contracts | A breaking change needs a decision record, a migration and compatibility fixtures. Applied migrations are never edited |

CI runs the tests, the linters, `govulncheck` and `npm audit` on every pull request. There is no automatic formatter for JavaScript or TypeScript; follow `.editorconfig` and the surrounding style.
