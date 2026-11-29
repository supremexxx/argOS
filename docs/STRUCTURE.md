# Planned monorepo structure

| Path | Responsibility |
|---|---|
| core/ | Go server and domain engines |
| dashboard/ | React/TypeScript UI |
| sdks/ | Native and cross-platform SDKs |
| protocol/ | Versioned schemas, API contracts and fixtures |
| cli/ | Administration and integration |
| deployments/ | Docker, Compose, Linux, Kubernetes and offline packages |
| tests/ | Cross-component conformance, integration and resilience |
| benchmarks/ | Reproducible performance measurements |
| examples/ | Dedicated synthetic Test Labs |
| docs/ | Architecture, ADRs and user documentation |
| tools/ | Development tooling |
| scripts/ | Local automation |
| .github/ | Contribution templates and future CI |

Directories will be created when needed; no empty implementation scaffolding is required.
