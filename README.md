# devfhir

A Go 1.22+ JSON FHIR server for small, synthetic test datasets. Run from this directory.

```sh
go run ./cmd/devfhir -queries queries.json
```

The default listener is 127.0.0.1:8080. Use `-addr` to change it. There is no authentication or TLS. Keep this server local and use synthetic data only. Go MemDB stores all documents and revisions in memory until the process exits. Searches scan the selected resource type.

Each instance serves one release, defaulting to **R4**. Use `GET /metadata` to check its FHIR version. When upgrading, remove the old `/stu3`, `/r4` or `/r5` suffix from your client base URL. Version-prefixed routes now return 404. Send batch and transaction bundles to `POST /`.

```sh
base=http://127.0.0.1:8080
curl -i -X PUT "$base/Patient/p1" -H 'Content-Type: application/fhir+json' \
  -d '{"resourceType":"Patient","id":"p1","active":true,"name":[{"family":"Lee","given":["Alex"]}]}'
curl "$base/Patient?_query=active-patients&surname=Le"
curl "$base/Patient/_search" -d 'given=alex&_count=10'
curl "$base/Patient/p1/_history"
```

## Select a release

Choose STU3, R4 or R5 at startup. Names are case-insensitive. An unsupported version stops startup. The `-fhir-version` flag overrides `FHIR_VERSION`, which overrides `server.fhirVersion` in the optional YAML file.

```sh
go run ./cmd/devfhir -fhir-version R5
FHIR_VERSION=STU3 go run ./cmd/devfhir
go run ./cmd/devfhir -config config.example.yaml
```

Each command starts a separate server. Run one at a time on the default port. The example file uses these settings.

```yaml
server:
  fhirVersion: R4
  port: 8080
  queries: queries.json
```

Optional `server.host` defaults to 127.0.0.1. `DEVFHIR_HOST` overrides it and `-addr` overrides both host and port. `-queries` overrides the query file path. Relative query file paths resolve from the working directory. Restarting to change releases clears the in-memory data.

In Go, use `devfhir.New()` for R4 or `s, err := devfhir.NewWithVersion("R5")` for an explicit release. Each server owns its database and decodes only its selected catalog. Use `s.Version()` or `db.Version()` to read the release name. Remove the old release argument from query handlers.

## Docker

Build from the repository root and publish the server only on localhost.

```sh
docker build -t devfhir .
docker run --rm -p 127.0.0.1:8080:8080 -e FHIR_VERSION=R5 devfhir
```

The image runs as UID 65532. Named query configuration stays outside the image. To run with the sample queries, mount a file readable by that UID.

```sh
docker run --rm -p 127.0.0.1:8080:8080 \
  -v "$PWD/queries.json:/queries.json:ro" devfhir -queries /queries.json
```

To run all three releases together, use `docker compose up --build`. The included Compose file binds STU3 to localhost port 8081, R4 to 8082 and R5 to 8083. Each instance has independent data and serves the same paths, such as `/Patient` and `/metadata`.

## Supported interactions

- POST Type, GET/PUT/DELETE Type/id, GET Type/id/_history/version, and GET Type[/id]/_history. PUT requires the body ID to match. POST assigns an ID. Writes maintain meta.versionId and meta.lastUpdated. Use If-Match for optimistic locking.
- POST a batch or transaction Bundle to `/`. Supported entries are POST Type and GET, PUT or DELETE Type/id with relative URLs. Transactions run in input order and roll back on entry failure. References to entry fullUrl values are rewritten, including forward references. Batch entries commit individually after structural checks.
- GET Type or form-encoded POST Type/_search. Repeated filters use AND and comma-separated alternatives use OR. Examples include `identifier=urn:mrn|123`, `birthdate=ge2000`, `name:contains=lee`, `subject=Patient/p1`, `_id=p1`, and `_lastUpdated=ge2025-01-01`. URL-encode reserved characters.
- Single-field lexical sorting with `_sort=-birthdate`, `_count` (default 100), `_offset`, next links, `_summary=count`, and one-hop `_include=Observation:subject` or `_revinclude=Observation:subject`. Included resources do not increase the match total.

## Local profile validation

Set `validation.mode` in `config.example.yaml` to `strict` and start the server with `go run ./cmd/devfhir -config config.example.yaml`. The [sample profile](examples/profiles/patient.json) requires an active Patient with at least one name and a family name on every name.

```yaml
validation:
  mode: strict
  directories:
    - examples/profiles
  profiles:
    Patient:
      - https://example.org/StructureDefinition/test-patient
```

Try a resource that lacks a family name. The first request checks it without storing it. The second attempts a write.

```sh
base=http://127.0.0.1:8080
patient='{"resourceType":"Patient","active":true,"name":[{"given":["Alex"]}]}'
curl -i "$base/Patient/\$validate" -H 'Content-Type: application/fhir+json' -d "$patient"
curl -i "$base/Patient" -H 'Content-Type: application/fhir+json' -d "$patient"
```

| Mode | Behavior |
| --- | --- |
| `off` (default) | Skip loading profiles and disable the operation. |
| `manual` | Enable `POST /Type/$validate` only. |
| `warn` | Also check POST and PUT writes. Save resources even with findings. |
| `strict` | Reject writes with error or fatal issues using HTTP 422 and an OperationOutcome. Warnings allow writes. |

The optional `enabled: false` disables validation regardless of mode. With `enabled: true` and no mode, validation defaults to manual.

- Send one JSON resource directly to `POST /Type/$validate`. Completed checks return HTTP 200 with an OperationOutcome, including for invalid resources. Malformed requests return 400. A validator execution failure returns 500 and blocks writes in either write mode.
- The server combines configured defaults for the type, repeated `?profile=` parameters on the operation, and the resource's `meta.profile` array. Every selected profile applies. Use a canonical URL or `url|version`. Unknown or mismatched profiles produce errors. With no selected profile the native validator reports a warning and allows writes.
- Successful writes with findings include an `X-Validation-Issues` count. Send `Prefer: return=OperationOutcome` for details in warn or strict mode. Bundle entries report findings in `response.outcome`. A rejected transaction rolls back all entries. Batch entries succeed or fail independently.
- Directories resolve relative to the YAML file. Each must contain local JSON StructureDefinition files, one per file. The loader scans once at startup without descending into subdirectories. Provide one version per canonical URL. When specified, `fhirVersion` must match the selected release exactly. No packages or profiles are downloaded. Mount the config and profile directories when using Docker.

### Scope of the native validator

The validator reads `snapshot.element` when supplied, otherwise it checks only rules explicitly in `differential.element`. It checks min/max cardinality, JSON primitive types, object shape for complex types, simple typed choices, and exact `fixed[x]` values. Use `base.max` to specify array representation when a repeating element is constrained to one. Nested minimums apply separately to each existing parent. Validation runs on submitted resources before the server assigns IDs and revision metadata.

These checks do not establish full FHIR conformance. There is no automatic base schema, inheritance, snapshot generation, lexical validation of dates or URIs, primitive extension handling, terminology, pattern matching or FHIRPath evaluation. Sliced profiles and rules beneath choice paths are rejected at startup. Other unsupported constraints are ignored. Use simple profiles with explicit rules for testing.

### Go integration

```go
s := devfhir.New()
err := s.LoadProfiles([]string{"examples/profiles"}, map[string][]string{
    "Patient": {"https://example.org/StructureDefinition/test-patient"},
})
if err != nil {
    log.Fatal(err)
}
s.ValidationMode = devfhir.ValidationStrict
```

For custom checks, assign an implementation of `devfhir.Validator` to `s.Validator`, set `s.ValidationMode`, and optionally set `s.Profiles` before serving. Implement `Validate(context.Context, devfhir.Resource, []string) ([]devfhir.Issue, error)`. Treat inputs as read-only and support concurrent calls. Return issues for validation findings and reserve errors for failures to run the checks.

## Named queries

The optional JSON file maps names to query definitions. The supplied active-patients query maps surname to family and fixes active to true. Unmapped parameters pass through. Fixed parameters replace caller values with the same key. Local result links expose the effective search. Avoid putting secrets in parameters.

To proxy a query, add an endpoint pointing at a trusted type search URL. For example, a second local server on port 8081 could receive this query.

```json
{
  "remote-patients": {
    "type": "Patient",
    "endpoint": "http://127.0.0.1:8081/Patient",
    "params": {"active": "true"},
    "rename": {"surname": "family"}
  }
}
```

The proxy sends a GET with the mapped parameters. Query keys already present in the endpoint take precedence. It returns the upstream JSON and status, including upstream paging URLs. It does not forward inbound credentials or follow redirects. Choose an upstream compatible with the configured release. The default timeout is 10 seconds and the response limit is 16 MiB.

### Go handlers

Register handlers on the server before serving. Go handlers in `s.Queries` take precedence over entries in `s.ConfiguredQueries` with the same name. Each handler receives a read-only database snapshot for the configured release and a copy of the request parameters without `_query`. Use the snapshot only during the call. Each returned document is a deep copy, so edits made by the handler stay local to the response.

- `db.Get("Patient", id)` returns a resource and a boolean indicating whether it exists.
- `db.All("Observation")` returns all current observations.
- `db.Search("Patient", url.Values{"active": {"true"}})` runs local FHIR filters and returns resources and an error.

For example, `GET /Patient?_query=by-domain&domain=example.org` finds patients by email domain.

```go
s := devfhir.New()
s.Queries["by-domain"] = func(ctx context.Context, db *devfhir.DB, typ string, q url.Values) ([]devfhir.Resource, error) {
    domain := strings.ToLower(q.Get("domain"))
    if typ != "Patient" || domain == "" {
        return nil, fmt.Errorf("expected Patient and a domain")
    }
    var matches []devfhir.Resource
    for _, patient := range db.All("Patient") {
        contacts, _ := patient["telecom"].([]any)
        for _, item := range contacts {
            contact, _ := item.(devfhir.Resource)
            value, _ := contact["value"].(string)
            if contact["system"] == "email" && strings.HasSuffix(strings.ToLower(value), "@"+domain) {
                matches = append(matches, patient)
                break
            }
        }
    }
    return matches, nil
}
log.Fatal(http.ListenAndServe("127.0.0.1:8080", s))
```

Handlers own all filtering. Return the full set of matches with the requested resourceType and a valid id on each resource. The server applies sorting, paging, summary and inclusion controls and builds the searchset Bundle. Paging links preserve the named query and its original parameters. Returning an error produces a 400 OperationOutcome. A malformed result with a missing or invalid ID or the wrong resource type produces a 500 OperationOutcome.

## Scope and verification

This is a partial implementation. It always checks resource type and update IDs. Local profile checks are optional. Terminology and reference resolution are unsupported. It does not convert between releases. XML, PATCH, conditional create/update/delete, chained and composite search, custom operations, subscriptions and full FHIRPath are outside this implementation. Dates use lexical comparisons and prefix matching without timezone normalization. Numeric comparisons omit implicit precision ranges and unit conversion. Search definitions can have partial path coverage. Unknown filters return 400. Request bodies are limited to 8 MiB.

The embedded catalogs derive resource types and simple search paths from HL7 FHIR release bundles for [STU3](https://hl7.org/fhir/STU3/search.html), [R4](https://hl7.org/fhir/R4/search.html) and [R5](https://hl7.org/fhir/R5/search.html). Run `go generate ./...` to refresh the three JSON files in `catalogs/` from HL7. Normal builds use the checked-in files.

```sh
go test -race ./...
go vet ./...
```
