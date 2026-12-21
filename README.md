# devfhir

A Go 1.27.0+ JSON FHIR server for small, synthetic test datasets. Run from this directory.

```sh
go run ./cmd/devfhir -config config.example.yaml
```

The default listener is 127.0.0.1:8080. Use `-addr` to change it. There is no authentication or TLS. Keep this server local and use synthetic data only. Go MemDB stores all documents and revisions in memory until the process exits. Searches scan the selected resource type.

Server-assigned IDs default to 32 lowercase hexadecimal characters. Set `server.idFormat: uuid`, `DEVFHIR_ID_FORMAT=uuid` or `-id-format uuid` for hyphenated UUIDv4 IDs. PUT preserves the supplied ID.

Each instance serves one release, defaulting to **R4**. Use `GET /metadata` to check its FHIR version. When upgrading, remove the old `/stu3`, `/r4` or `/r5` suffix from your client base URL. By default, version-prefixed routes return 404. Set `server.basePath`, `DEVFHIR_BASE_PATH` or `-base-path` to mount all interactions under a path such as `/fhir`. Send batch and transaction bundles to the configured base URL (default `POST /`).

```sh
base=http://127.0.0.1:8080
curl -i -X PUT "$base/Patient/p1" -H 'Content-Type: application/fhir+json' \
  -d '{"resourceType":"Patient","id":"p1","active":true,"name":[{"family":"Lee","given":["Alex"]}]}'
curl "$base/Patient?_query=active-patients&surname=Le"
curl "$base/Patient/_search" -d 'given=alex&_count=10'
curl "$base/Patient/p1/_history"
```

See the [configuration reference](CONFIGURATION.md) for YAML fields, defaults, command-line flags and environment overrides.

## Local development with mise

If you use mise, install Go 1.27 and start the server with `config.example.yaml`.

```sh
mise trust
mise install go
mise run dev
```

Run `mise run check` to run the race tests, Go vet and `git diff --check`. You can also run `mise run test` or `mise run vet` separately.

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
```

Optional `server.host` defaults to 127.0.0.1. `DEVFHIR_HOST` overrides it and `-addr` overrides both host and port. Restarting to change releases clears the in-memory data.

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
  -v "$PWD/config.example.yaml:/config.yaml:ro" devfhir -config /config.yaml
```

To run all three releases together, use `docker compose up --build`. The included Compose file binds STU3 to localhost port 8081, R4 to 8082 and R5 to 8083. Each instance has independent data and serves the same paths, such as `/Patient` and `/metadata`.

## Supported interactions

- POST Type, GET/PUT/DELETE Type/id, GET Type/id/_history/version, and GET Type[/id]/_history. PUT requires the body ID to match. POST assigns an ID. Writes maintain meta.versionId and meta.lastUpdated. Use If-Match for optimistic locking.
- POST a batch or transaction Bundle to `/`. Supported entries are POST Type and GET, PUT or DELETE Type/id with relative URLs. Transactions run in input order and roll back on entry failure. References to entry fullUrl values are rewritten, including forward references. Batch entries commit individually after structural checks.
- GET Type or form-encoded POST Type/_search. Repeated filters use AND and comma-separated alternatives use OR. Examples include `identifier=urn:mrn|123`, `birthdate=ge2000`, `name:contains=lee`, `subject=Patient/p1`, `_id=p1`, and `_lastUpdated=ge2025-01-01`. URL-encode reserved characters.
- Single-field lexical sorting with `_sort=-birthdate`, `_count` (default 100), `_offset`, next links, `_summary=count`, and one-hop `_include=Observation:subject` or `_revinclude=Observation:subject`. Use `_include:iterate=Organization:partof` to follow references recursively. Each resource appears once, and included resources do not increase the match total. See [reference extensions and include aliases](CONFIGURATION.md#reference-extensions-and-include-aliases).

## Profile validation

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
- Directories resolve relative to the YAML file. Put one JSON StructureDefinition, ValueSet or CodeSystem per file. The loader scans the top level once at startup. Provide one local version per canonical URL. If supplied, `fhirVersion` must match the selected release.

### Implementation guide packages

Run the [US Core example](examples/us-core.yaml) from the repository root. This enables strict Patient validation for R4 and downloads US Core 6.1.0 and its dependencies on first startup. Allow about 540 MiB of disk space for this example. The default configuration downloads nothing.

```sh
go run ./cmd/devfhir -config examples/us-core.yaml
```

From another terminal, try a Patient with an invalid gender code. The OperationOutcome should include a `code-invalid` issue.

```sh
curl -i 'http://127.0.0.1:8080/Patient/$validate' \
  -H 'Content-Type: application/fhir+json' \
  -d '{"resourceType":"Patient","identifier":[{"system":"urn:test","value":"123"}],"name":[{"family":"Lee"}],"gender":"invalid"}'
```

Set these options under `validation`.

| Option | Behavior |
| --- | --- |
| `packages` | List of package `name` and exact `version` pairs. Dependency versions must also be pinned. |
| `registry` | Defaults to `https://packages.fhir.org`. A trusted mirror must serve a gzipped tar archive at `/{name}/{version}`. |
| `cacheDir` | Defaults to `devfhir/packages` under the OS user cache. Relative paths resolve beside the YAML file. Use separate directories for different registries. |
| `offline` | Set to `true` to require all packages and dependencies in the cache. A cache miss stops startup. |

The loader downloads each missing package once, checks its manifest, and indexes conformance resources on disk. Local files take precedence over packages. Explicit packages take precedence over transitive dependencies. The first matching canonical wins within each level. A versioned canonical selects that specific resource version. Profiles configured as defaults and local profiles compile at startup. Other package profiles compile on first use. Requests never fetch a profile URL. Keep the cache accessible while the server runs.

For Docker, mount the configuration read-only and persist the writable cache between runs.

```sh
docker run --rm -p 127.0.0.1:8080:8080 \
  -v "$PWD/examples/us-core.yaml:/config.yaml:ro" \
  -v devfhir-cache:/cache devfhir -config /config.yaml
```

### ANW network scenarios

Run `go run ./cmd/devfhir -config examples/anw-network.yaml` for an in-memory STU3 endpoint at `http://127.0.0.1:8080/fhir`. Check `GET /fhir/metadata` and POST transaction bundles to `/fhir`. The [network configuration](examples/anw-network.yaml) generates UUIDv4 resource IDs, leaves validation off and requires no profile packages.

The scenario query `GET /fhir/Patient?_id=p&_include=PractitionerRole:organization` includes the patient's general practitioners, the roles referenced by the Dutch practitioner-role extension and their organizations. This expansion applies only when configured. The Nuts proxy handles authorization and removes `_query=ANW-zorg` from list requests.

For Aspire, enable [OpenTelemetry tracing](CONFIGURATION.md#opentelemetry-tracing) with the scenario's OTLP environment variables. The executable exports HTTP server spans directly.

Strict profile checks accept the Dutch name assembly extension with `valueCode: NL4`. The network fixtures still need vital-sign categories and quantity units, the ZIB height coding and allergy manifestations from the bound ValueSet before a strict seed can complete.

### Dutch ANW Bronhouder v1.1.0

Run `go run ./cmd/devfhir -config examples/anw.yaml` for the [ANW Bronhouder capability statement](https://nuts-foundation.github.io/nl-anw-ig/en/CapabilityStatement-ANWBronhouderCapabilityStatement-v1.1.0.html). This statement uses FHIR STU3 (3.0.2). The [example configuration](examples/anw.yaml) loads all 12 profile URLs at startup and advertises them in `GET /metadata` under `profile`.

- Ten Nictiz definitions come from [ZIB 2017 version 2.4.0](https://simplifier.net/packages/nictiz.fhir.nl.stu3.zib2017/2.4.0). Its manifest lists 3.0.1 and its definitions use 3.0.2. This version includes the practitioner-role extension needed by the profiles.
- The two Nuts definitions are local test profiles. [Nursing report](examples/anw/nursing-report.json) models the fixed status, SNOMED coding, title extension, subject, date, performer and string value from the [published nursing report](https://simplifier.net/anw/nl-core-nursingreport). [Time registration](examples/anw/time-charge.json) applies the four mandatory fields in the [ANW time-registration guide](https://github.com/nuts-foundation/nl-anw-ig/blob/main/input/pagecontent/technical-implementation-time-registration.md). Use the [STU3 occurrence choice](https://hl7.org/fhir/STU3/chargeitem.html), for example `occurrenceDateTime`. The guide's example spells it `occurence`.

Set `meta.profile` on writes to select a profile for strict validation and make the resource searchable by that URL. The STU3 `validation.supportedProfiles` list advertises alternatives. Only `validation.profiles` applies mandatory defaults to every resource of a type. For example, a pulse rate and a blood pressure are both Observations with different constraints.

```sh
curl -G http://127.0.0.1:8080/Observation \
  --data-urlencode 'patient=test' \
  --data-urlencode '_profile=http://nictiz.nl/fhir/StructureDefinition/zib-PulseRate' \
  --data-urlencode '_sort=-date' --data-urlencode '_count=5'
```

Run `DEVFHIR_TEST_ANW=1 go test -count=1 ./cmd/devfhir -run TestANW` to test strict writes, profile searches, sorting, paging and Patient and ValueSet reads. This uses the package cache and downloads missing dependencies. The example covers profile testing and does not implement Nuts authorization or certify full ANW conformance.

### Dutch NL Core Patient

Run the [NL Core configuration](examples/nl-core.yaml) to validate R4 Patients against the Nictiz `nl-core-Patient` profile from `nictiz.fhir.nl.r4.nl-core` version `0.12.1-beta.1`.

```sh
go run ./cmd/devfhir -config examples/nl-core.yaml
```

A usual name requires a given name. This request reports a missing `Patient.name[0].given`. Sending the same resource to `POST /Patient` returns 422 in strict mode.

```sh
curl 'http://127.0.0.1:8080/Patient/$validate' \
  -H 'Content-Type: application/fhir+json' \
  -d '{"resourceType":"Patient","name":[{"use":"usual"}]}'
```

Run `DEVFHIR_TEST_NL_CORE=1 go test -count=1 -run '^TestNLCorePatient$' .` to exercise the published package. Set `DEVFHIR_TEST_CACHE` to choose the package cache directory and `DEVFHIR_TEST_OFFLINE=1` to require a populated cache. Ordinary tests use local fixtures.

### Dynamic registration and FHIRPath

Start with `go run ./cmd/devfhir -config examples/advanced.yaml`. This example enables `validation.dynamic` and `validation.fhirPath` in strict mode. Both options default to false. Register the [example profile](examples/active-patient.json) from another terminal and submit an active Patient without a name.

```sh
base=http://127.0.0.1:8080
curl -i -X PUT "$base/StructureDefinition/active-patient" \
  -H 'Content-Type: application/fhir+json' --data-binary @examples/active-patient.json
curl -i "$base/Patient" -H 'Content-Type: application/fhir+json' \
  -d '{"resourceType":"Patient","meta":{"profile":["https://example.org/StructureDefinition/active-patient"]},"active":true}'
```

The second request returns HTTP 422 with the invariant `active-1`. Add `"name":[{"family":"Lee"}]` to satisfy it. Registration makes a profile available by canonical URL. Select it using `meta.profile` or the operation's `profile` parameter. Configured defaults must resolve at startup.

- **Dynamic registry.** POST, PUT and DELETE on StructureDefinition, ValueSet and CodeSystem update the native validator. Each canonical must be unique within its resource type, including files and packages. Register dependencies before their consumers. Later entries in a transaction see earlier registrations, and rollback discards them. A rejected registration leaves the previous version active. Dynamic definitions disappear on restart. Enable this only for trusted test clients.
- **FHIRPath.** The native validator compiles `constraint.expression` with [gofhir/fhirpath](https://pkg.go.dev/github.com/gofhir/fhirpath). It checks the resource and each applicable element, including repeated elements and matched slices. The current item is the focus and `%resource` is the submitted resource. False results use the constraint's severity, key and human message. Empty results pass. Invalid expressions fail profile compilation. Evaluation failures return HTTP 500. XPath-only constraints are skipped. External reference resolution and terminology lookups inside expressions are unavailable.

### Optional FHIR services

Only configure trusted services for your selected release. Use synthetic data. Both integrations are off by default. Package cache `offline` controls package downloads only. The service clients use FHIR JSON, refuse redirects and limit each response to 4 MiB. A failed service call blocks the write in both warn and strict modes.

**Terminology fallback** works alongside native checks. Set `validation.terminologyServer` to a FHIR base URL, for example `http://127.0.0.1:8090/fhir`. When a required or extensible binding cannot be expanded locally, devfhir posts Parameters containing the ValueSet URL, optional version and the submitted code, Coding or CodeableConcept to `ValueSet/$validate-code`. It expects a boolean `result`. Complete local sets take precedence. Identical lookups share a result within one validation request.

**External validation** uses a separate configuration. Run this example on a different address from the validator.

```yaml
server:
  port: 8081
validation:
  mode: strict
  externalValidator: http://127.0.0.1:8080
  profiles:
    Patient:
      - https://example.org/StructureDefinition/active-patient
```

The external server receives the entire submitted resource at `POST /Type/$validate` once per selected profile, or once without a profile if none was selected. It must return HTTP 200 and an OperationOutcome. The upstream server manages its own profiles and terminology. Omit native directories, packages, dynamic registration, FHIRPath and terminology settings in this configuration. Never point the external validator back to the calling server.

For embedding in Go, use `s.ConfigureValidation(directories, profiles, packages, devfhir.ValidationOptions{Dynamic: true, FHIRPath: true})` before serving and set `s.ValidationMode`. The `External` and `Terminology` fields accept the corresponding base URLs.

### Scope of the native validator

- **Inheritance.** A supplied snapshot takes precedence. Otherwise devfhir follows `baseDefinition` and overlays differential elements by ID, falling back to path and slice name. It rejects circular dependencies and missing custom bases. For standalone local profiles, a missing standard base for the same type leaves only the declared rules. Include the matching FHIR core package for base rules.
- **Elements.** Checks include min/max cardinality per parent, primitive JSON types, object shape, simple typed choices, exact fixed values and subset patterns. Use `base.max` when a repeating field is constrained to one. Checks run before ID and revision metadata assignment.
- **Slices and extensions.** Use value or pattern discriminators on simple paths or `$this`, including required bindings to locally expanded ValueSets or a configured terminology service. Type and profile discriminators support `$this`. The validator resolves a single referenced complex datatype profile per element or slice. It checks primitive extensions through JSON underscore fields such as `_gender` and parallel arrays such as `_given` when the profile declares the primitive type. Slice counts, ordering, open, open-at-end and closed groups are checked. Extension slices can use the canonical URL of a referenced Extension profile. The validator applies its child constraints, including nested extension slices. Supply explicit element IDs for complex slice hierarchies.
- **Local terminology.** Required bindings reject nonmembers. Extensible bindings report warnings. Primitive codes, Coding and CodeableConcept are supported, including bindings on Extension slices using `valueCode`, `valueCoding` or `valueCodeableConcept`. Local expansion uses nested `expansion.contains`, explicit include/exclude concepts, complete CodeSystems and simple ValueSet imports. Without a terminology server, missing or partial terminology, filters and unsupported intersections produce an `incomplete` warning, which permits writes even in strict mode.

This is a development validator with partial FHIR coverage. It does not implement full snapshot generation, reslicing, arbitrary discriminator expressions, profiles on multiple alternative datatypes or lexical date and URI checks. Unsupported discriminator types and rules below choice paths fail profile compilation. Other unsupported constraints may be ignored.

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

For packages, call `s.LoadValidation(directories, profiles, devfhir.PackageConfig{Packages: []devfhir.Package{{Name: "hl7.fhir.us.core", Version: "6.1.0"}}})` before serving and check the returned error.

For custom checks, assign an implementation of `devfhir.Validator` to `s.Validator`, set `s.ValidationMode`, and optionally set `s.Profiles` before serving. Implement `Validate(context.Context, devfhir.Resource, []string) ([]devfhir.Issue, error)`. Treat inputs as read-only and support concurrent calls. Return issues for validation findings and reserve errors for failures to run the checks.

## Named queries

Define named searches in the optional top-level `queries` section of the YAML file passed to `-config`. Each query searches this server’s in-memory resources. The following example is included in `config.example.yaml`.

```yaml
queries:
  active-patients:
    type: Patient
    params:
      active: "true"
    rename:
      surname: family
```

`GET /Patient?_query=active-patients&surname=Doe` runs the same search as `GET /Patient?active=true&family=Doe`.

The request type must match `type`. Keys in `rename` are translated first. Other parameters pass through. Fixed `params` then override caller values. Bundle links show the effective search, so avoid putting secrets in parameters. The CLI rejects unknown query fields, including `endpoint`.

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

This is a partial implementation. It always checks resource type and update IDs. Local profile checks are optional. Reference resolution during validation is unsupported. It does not convert between releases. XML, PATCH, conditional create/update/delete, chained and composite search, custom operations, subscriptions and full FHIRPath are outside this implementation. Dates use lexical comparisons and prefix matching without timezone normalization. Numeric comparisons omit implicit precision ranges and unit conversion. Search definitions can have partial path coverage. Unknown filters return 400. Request bodies are limited to 8 MiB.

The embedded catalogs derive resource types and simple search paths from HL7 FHIR release bundles for [STU3](https://hl7.org/fhir/STU3/search.html), [R4](https://hl7.org/fhir/R4/search.html) and [R5](https://hl7.org/fhir/R5/search.html). Run `go generate ./...` to refresh the three JSON files in `catalogs/` from HL7. Normal builds use the checked-in files.

```sh
go test -race ./...
go vet ./...
```
