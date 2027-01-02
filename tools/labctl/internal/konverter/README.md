# Konverter

A private package that converts explicitly supplied Docker Compose inputs into
Kubernetes manifests for [labctl](../../../../docs/labctl-design.md#konverter-integration).
It also powers a standalone command for offline conversion. Konverter does not
deploy workloads or install controllers.

## Use

To build and run the standalone command from the repository root:

```bash
go -C tools/labctl build -trimpath -o bin/konverter ./cmd/konverter
tools/labctl/bin/konverter --compose compose.yaml --output manifests.yaml
tools/labctl/bin/konverter --config common.yaml --config stack.yaml \
  --compose compose.yaml --output manifests.yaml
tools/labctl/bin/konverter --help
```

Configuration is explicit. There is no ambient environment inheritance,
automatic `.env` discovery, cluster discovery or implicit privilege grant.
Unsupported settings fail by default. See
[partial conversion](docs/configuration.md#partial-conversion) for the
standalone command's explicit exceptions.

Output includes Deployments, Services, ConfigMaps and Namespaces, plus explicit
selected storage, read-only RBAC, Traefik routes and Cilium policies.
Conversion is deterministic and rejects resource name collisions. The
standalone command encodes the complete output before replacing an existing
file. The parent directory must exist; new output files are private and
replacements preserve their mode. Known input aliases (including hard links)
and dangling output symlinks are rejected. This is not a multi-file transaction
or a power-loss durability guarantee.

**Conversion success is not Compose runtime equivalence.** Review diagnostics,
storage identities, public ports and security boundaries before applying.
Manifests and ConfigMaps can contain plaintext configuration; protect them.
Exit codes are 0 for success/help, 1 for invalid configuration/conversion and
2 for usage/filesystem errors.

## Documentation

- [Configuration](docs/configuration.md): inputs, workload mappings and profiles.
- [Networking](docs/networking.md): publication, routing and policy boundaries.
- [Storage](docs/storage.md): snapshots, claims, NFS and ephemeral storage.
- [Homepage](docs/homepage.md): route-based discovery.

## Development

Konverter uses labctl's Go module and runs in the repository's Go test suite.

```bash
task dev:test-go
go -C tools/labctl test -race ./internal/konverter/...
```

Tests are offline converter regressions, with minimal public fixtures under
`testdata/go/`. Keep invalid-input, safety and failure-preservation cases:
successful live workloads cannot exercise those boundaries.

`internal/compose` checks and snapshots inputs before normalization can hide
unsupported declarations. `internal/conversion` translates that normalized
project into resources without filesystem or CLI dependencies. `internal/manifest`
encodes the result and handles standalone file replacement. Labctl owns
deployment, resource ownership and application acceptance.

Imported from konverter revision `365af5d72a76a6930dd91c5cf191befd623e55bf`.

Regular-file reads are synchronous: cancellation is checked at conversion
boundaries, but cannot interrupt a regular-file read stalled by the filesystem.
