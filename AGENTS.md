# Working on devfhir

This guide applies to the whole repository. devfhir is a small, in-memory JSON FHIR server for development and testing. Use synthetic data only. The server has no authentication or TLS. Keep test listeners on loopback and use local HTTP test servers for service integrations.

## Getting started

Use Go 1.27.0 or newer. Run commands from the repository root.

```sh
go run ./cmd/devfhir -config config.example.yaml
```

Check the active release with `GET http://127.0.0.1:8080/metadata`. The example starts R4 with validation off. Restarting clears resources and history. Downloaded implementation guide packages persist in the user cache.

## Code map and design

- `cmd/devfhir/main.go` starts the listener. `cmd/devfhir/config.go` handles flags, environment overrides and strict YAML decoding. Keep one executable with one release per instance. Release selection follows `-fhir-version`, then `FHIR_VERSION`, then `server.fhirVersion`, then R4. STU3, R4 and R5 share unprefixed routes.
- `server.go` implements the HTTP handler, CRUD, history and metadata. Resources are JSON maps. Preserve JSON number precision and treat stored revisions as immutable.
- `bundle.go` routes entries through the same interaction code as direct requests. A transaction shares one MemDB write transaction and rolls back on failure. Batch entries commit independently. Keep dynamic profile changes in the same transaction as their resources.
- `search.go`, `include.go` and `handler.go` implement search, inclusion and named queries. Go handlers in `s.Queries` receive a read-only database view and return all matching resources. The server sorts, pages and builds the Bundle. Configured presets and proxies use `s.ConfiguredQueries`.
- `catalog.go` embeds the generated search catalogs. Edit `internal/gencatalog/main.go` for extraction changes. Run `go generate ./...` only for an intentional refresh. It downloads HL7 bundles and rewrites all three files under `catalogs/`. Review the generated diff.
- `validation.go` exposes the public validation API and handles HTTP validation modes and OperationOutcome responses. `dynamic.go` keeps registry snapshots in MemDB transactions.
- `internal/validation/` owns the validation engine. Its `registry.go`, `packages.go` and `dynamic.go` load definitions. `profiles.go`, `slicing.go`, `primitive.go` and `stu3.go` handle structural constraints. `invariants.go`, `terminology.go` and `services.go` handle FHIRPath and terminology or validator integrations.

## Validation behavior

Keep validation and outbound services opt-in. Completed `$validate` checks return HTTP 200 with findings and never persist resources. Strict writes reject error or fatal findings with 422. Warn mode accepts findings. A failure to run validation blocks writes in either write mode.

Configured `validation.profiles` apply to every resource of the specified type. STU3 `validation.supportedProfiles` advertises alternatives. For example, the ANW Observation profiles are selected individually through `meta.profile`. Preserve this distinction when changing profile selection or metadata.

## Verification

Format changed Go files with `gofmt -w`. Add focused regression tests for behavior changes. Use `testutil.Call` from `internal/testutil` for HTTP tests. Put profile rule tests in `internal/validation` and server behavior tests in the root package. Cover all affected releases and exercise rollback when changing writes. Keep ordinary tests independent of public FHIR registries.

```sh
go test -race -count=1 ./...
go vet ./...
git diff --check
```

Run the relevant opt-in tests for package, profile or release-specific changes. These may download packages on first use.

```sh
DEVFHIR_TEST_NL_CORE=1 go test -count=1 -run '^TestNLCorePatient$' .
DEVFHIR_TEST_ANW=1 go test -count=1 -run '^TestANW$' ./cmd/devfhir
```

NL Core uses R4. Its test accepts `DEVFHIR_TEST_CACHE` and `DEVFHIR_TEST_OFFLINE=1`. ANW uses STU3 and the default package cache. Its two Nuts profiles are local test definitions. These tests cover selected interactions. Full FHIR and implementation guide conformance remain outside their scope.

Update `README.md` and relevant YAML or JSON examples when changing public behavior or configuration. Report tests run, skipped checks and known limitations. Commit and push when the user requests it.
