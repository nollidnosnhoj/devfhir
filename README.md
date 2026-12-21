# devfhir

devfhir is an in-memory JSON FHIR server for local development and integration tests. Use it to try FHIR requests, test a client against different releases, or check synthetic resources against profiles. Restarting clears all resources and history.

**Keep devfhir on localhost and use synthetic data only.** It has no authentication or TLS.

## Disclaimer

This application was 100% written using AI (Codex). 

## Quick start

Choose one of the following options to start an R4 server at `http://127.0.0.1:8080`.

### Docker

Run the published image directly from GitHub Container Registry.

```sh
docker run --rm -p 127.0.0.1:8080:8080 ghcr.io/nollidnosnhoj/devfhir:latest
```

GitHub Actions updates `latest` on pushes to `main` unless only `README.md` changed. To pin a release, replace `latest` with a published Git tag such as `v0.1.0`. Pushing a version tag leaves `latest` unchanged.

### Docker Compose

Save this as `compose.yaml` in an empty directory, then run `docker compose up` from that directory.

```yaml
services:
  devfhir:
    image: ghcr.io/nollidnosnhoj/devfhir:latest
    ports:
      - "127.0.0.1:8080:8080"
```

To try all three FHIR releases, run `docker compose up --build` from the repository root. The repository’s [compose.yaml](compose.yaml) builds from source and runs independent servers for STU3 on port 8081, R4 on 8082 and R5 on 8083.

### Go

With Go 1.27.0 or newer, install and run the CLI from the repository root.

```sh
go install ./cmd/devfhir
devfhir
```

To run directly from source without adding the Go binary directory to your `PATH`, use `go run ./cmd/devfhir`.

### Try it

In another terminal, check the FHIR release, create a Patient and search by family name.

```sh
base=http://127.0.0.1:8080
curl "$base/metadata"
curl -X PUT "$base/Patient/p1" -H 'Content-Type: application/fhir+json' \
  -d '{"resourceType":"Patient","id":"p1","name":[{"family":"Lee"}]}'
curl "$base/Patient?family=Lee"
```

The search returns a Bundle containing `Patient/p1`.

## Features

- **Resources** — Create, read, update and delete resources. Retrieve past versions and use `If-Match` to prevent conflicting updates.
- **Search** — Filter, sort and page results, follow references with `_include` and `_revinclude`, or define named queries.
- **Bundles** — Submit independent batch requests or run a transaction that rolls back if any entry fails.
- **Validation** — Check resources with `$validate` or validate writes against local profiles and implementation guide packages.

FHIR support is partial. XML, PATCH, conditional writes, chained search and conversion between releases are unsupported.

## Configuration

Pass a YAML file at startup with `go run ./cmd/devfhir -config config.example.yaml`. For Docker, mount the same file read-only.

```sh
docker run --rm -p 127.0.0.1:8080:8080 \
  -v "$PWD/config.example.yaml:/config.yaml:ro" \
  ghcr.io/nollidnosnhoj/devfhir:latest -config /config.yaml
```

The [example configuration](config.example.yaml) has three optional sections.

| Section | What it controls |
| --- | --- |
| [`server`](CONFIGURATION.md#server) | FHIR release, host, port, base path and generated ID format |
| [`queries`](CONFIGURATION.md#named-queries) | Named searches with fixed filters and parameter aliases |
| [`validation`](CONFIGURATION.md#validation) | Profiles, packages, optional services and validation mode (`off` by default) |

Flags override environment variables, which override YAML settings. For example, `FHIR_VERSION=R5 go run ./cmd/devfhir` starts R5 with the same routes. See the [configuration reference](CONFIGURATION.md) for all settings and defaults.

## Architecture

The [CLI](cmd/devfhir/) starts a Go [HTTP handler](server.go) for one FHIR release. Direct requests and [Bundle entries](bundle.go) share the same interaction code. Each instance stores resources and their revisions in Go MemDB.

[Search](search.go) uses the release’s [embedded catalog](catalogs/) to scan resources of the requested type. This keeps setup simple for small datasets. The optional [validation engine](internal/validation/) checks profiles independently of storage. Downloaded packages stay in the local cache across restarts.

## License

This project is licensed under the [MIT License](LICENSE).
