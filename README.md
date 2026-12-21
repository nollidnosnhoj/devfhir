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
- **Search** — Filter, sort and page results, follow references with `_include` and `_revinclude`, or define [named queries](#named-queries).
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

## Named queries

Clients select a named search with `_query`, for example `GET /Patient?_query=active-patients&surname=Lee`. devfhir supports three types of named queries.

| Query type | When to use it | Registration |
| --- | --- | --- |
| Configured query (preset) | Rename parameters or enforce fixed filters. | YAML `queries` or Go `s.ConfiguredQueries` |
| Parameter handler | Validate inputs, apply defaults or compute search parameters at request time. | Go `s.ParamQueries` |
| Resource handler | Look up related records or select matching resources directly. | Go `s.Queries` |

If names overlap, devfhir checks `s.Queries`, then `s.ParamQueries`, then `s.ConfiguredQueries`. Both Go handlers receive a copy of the request parameters without `_query`. Handler errors produce HTTP 400 with an OperationOutcome.

### Configured queries (presets)

**YAML and Go register the same kind of preset.** At startup, the CLI loads the top-level YAML `queries` section directly into `s.ConfiguredQueries`. When embedding devfhir, you can populate that map yourself. Either way, the server runs the same local search.

#### YAML registration for the CLI

This preset comes from the [example configuration](config.example.yaml).

```yaml
queries:
  active-patients:
    type: Patient
    params:
      active: "true"
    rename:
      surname: family
```

#### Equivalent Go registration when embedding devfhir

```go
s := devfhir.New()
s.ConfiguredQueries["active-patients"] = devfhir.Query{
    Type:   "Patient",
    Params: map[string]string{"active": "true"},
    Rename: map[string]string{"surname": "family"},
}
```

Both versions rename `surname` to `family`, then apply the fixed `active=true` filter even if the caller supplies `active=false`. Other parameters pass through. Bundle links show the resulting local search. See the [configuration reference](CONFIGURATION.md#named-queries) for field details.

### Parameter handlers (`s.ParamQueries`)

This handler requires a surname and defaults to active patients. `GET /Patient?_query=by-surname&surname=Lee&_count=5` searches for `family=Lee&active=true&_count=5`. Callers can pass `active=false` to find inactive patients.

```go
s := devfhir.New()
s.ParamQueries["by-surname"] = func(ctx context.Context, typ string, q url.Values) (url.Values, error) {
    if typ != "Patient" || q.Get("surname") == "" {
        return nil, errors.New("expected a Patient search with surname")
    }
    q["family"] = q["surname"]
    q.Del("surname")
    if !q.Has("active") {
        q.Set("active", "true")
    }
    return q, nil
}
```

Return the full set of filters and result controls to use. The server validates them, runs the local search and uses the returned parameters in Bundle links.

### Resource handlers (`s.Queries`)

For example, `GET /Patient?_query=by-ids&id=a&id=b&_count=1` looks up two patients and returns one match per page. The handler skips missing IDs and removes duplicates.

```go
s := devfhir.New()
s.Queries["by-ids"] = func(ctx context.Context, db *devfhir.DB, typ string, q url.Values) ([]devfhir.Resource, error) {
    if typ != "Patient" || q.Get("id") == "" {
        return nil, errors.New("expected a Patient search with at least one id")
    }
    var matches []devfhir.Resource
    seen := make(map[string]bool)
    for _, id := range q["id"] {
        if seen[id] {
            continue
        }
        seen[id] = true
        if patient, ok := db.Get(typ, id); ok {
            matches = append(matches, patient)
        }
    }
    return matches, nil
}
```

The handler has a read-only database snapshot for the duration of the call. Use `db.Get` for one resource, `db.All` for all current resources of a type or `db.Search` for local FHIR filters. These methods return copies you can customize safely. Pass only filters to `db.Search` and leave result controls such as `_count` and `_sort` to the server.

Return all matches with the requested resource type and valid IDs. The server sorts and pages the matches, expands includes and builds the search Bundle. Paging links retain the named query so each page runs the handler again.

## Architecture

The [CLI](cmd/devfhir/) starts a Go [HTTP handler](server.go) for one FHIR release. Direct requests and [Bundle entries](bundle.go) share the same interaction code. Each instance stores resources and their revisions in Go MemDB.

[Search](search.go) uses the release’s [embedded catalog](catalogs/) to scan resources of the requested type. This keeps setup simple for small datasets. The optional [validation engine](internal/validation/) checks profiles independently of storage. Downloaded packages stay in the local cache across restarts.

## License

This project is licensed under the [MIT License](LICENSE).
