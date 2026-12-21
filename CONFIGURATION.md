# Configuring devfhir

To customize the server, copy [config.example.yaml](config.example.yaml) to the repository root as `config.yaml` and pass it explicitly.

```sh
go run ./cmd/devfhir -config config.yaml
```

Without `-config`, devfhir uses built-in defaults and any environment or flag overrides. It does not automatically read `config.yaml`. The server reads configuration at startup and rejects unknown YAML fields. Restart after editing the file. Restarting clears resources and history but keeps cached packages.

All three top-level sections are optional. This example runs locally with one named query and no outbound services.

```yaml
server:
  fhirVersion: R4
  host: 127.0.0.1
  port: 8080

queries:
  active-patients:
    type: Patient
    rename:
      surname: family
    params:
      active: "true"

validation:
  mode: off
```

## Server

Command-line flags take precedence over environment variables, then YAML, then defaults.

| YAML key | Default | Environment | Flag | Values |
| --- | --- | --- | --- | --- |
| `server.fhirVersion` | `R4` | `FHIR_VERSION` | `-fhir-version` | `STU3`, `R4` or `R5`, case-insensitive |
| `server.idFormat` | `hex` | `DEVFHIR_ID_FORMAT` | `-id-format` | `hex` or `uuid`, case-insensitive |
| `server.basePath` | `/` | `DEVFHIR_BASE_PATH` | `-base-path` | Absolute URL path such as `/fhir` |
| `server.host` | `127.0.0.1` | `DEVFHIR_HOST` | `-addr` | Listener hostname or IP |
| `server.port` | `8080` | None | `-addr` | Integer from 1 to 65535 |

`-addr` replaces both host and port. For example, `-addr 127.0.0.1:8090` changes the local listener. Check the active release at `GET /metadata`. The [Docker image](README.md#docker) sets `DEVFHIR_HOST=0.0.0.0` inside the container. Publish ports only on loopback. The server has no authentication or TLS. Use synthetic data only.

`hex` generates 32 lowercase hexadecimal characters. `uuid` generates lowercase, hyphenated UUIDv4 IDs. The setting applies to standalone POST creates and POST entries in batches and transactions. Transaction references use the assigned IDs. PUT keeps the client-supplied ID.

A base path replaces the root mount. With `/fhir`, use `GET /fhir/metadata` and POST bundles to `/fhir` or `/fhir/`. Keep bundle request URLs relative, such as `Patient` or `Patient/p`. Path segments allow ASCII letters, digits and `._~-`, excluding `.` and `..` segments.

## OpenTelemetry tracing

The executable exports traces only when `OTEL_TRACES_EXPORTER=otlp`. Set `OTEL_TRACES_EXPORTER=none` or `OTEL_SDK_DISABLED=true` to disable tracing. For a local OTLP/HTTP collector, run

```sh
OTEL_TRACES_EXPORTER=otlp \
OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 \
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf \
OTEL_SERVICE_NAME=bronhouder-fhir \
OTEL_RESOURCE_ATTRIBUTES=deployment.environment=e2e,flow=self-flow \
go run ./cmd/devfhir -config examples/anw-network.yaml
```

The exporter uses HTTP/protobuf and appends `/v1/traces` to the collector base URL. Use `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` for a full trace URL. The default service name is `devfhir`. Only traces are exported. The server continues incoming W3C trace context and records the HTTP method and status. It omits request paths, query strings, resource bodies and authorization headers. Keep resource attributes free of sensitive data. SIGINT and SIGTERM trigger a bounded shutdown and trace flush.

## Reference extensions and include aliases

Both settings default to empty. See [the ANW network configuration](examples/anw-network.yaml) for a working example.

- `server.referenceExtensions` maps `ResourceType:parameter-name` to a dotted parent element `path` and an exact extension `url`. The server reads matching extensions' `valueReference` fields, including on repeated parents. The new parameter supports reference filters and includes and appears in metadata. Existing parameters cannot be replaced.
- `server.includeAliases` maps a search resource type and an exact `_include` value to a list of reference parameters. Rules on the search type apply to page matches. Rules on other types apply iteratively to included resources. Alias values use registered parameter names and do not expand other aliases.

For example, the configured ANW alias on Patient expands `_include=PractitionerRole:organization` to the following explicit query.

```text
/fhir/Patient?_id=p&_include=Patient:general-practitioner&_include=Patient:practitioner-role&_include:iterate=PractitionerRole:organization
```

Iterative rules follow local references from matching and included resources until no new resources are found. Cycles and shared targets produce a single entry per resource. Ordinary `_include` and `_revinclude` remain one hop.

## Named queries

Under `queries`, each key is a name clients pass to `_query`. By default there are no configured queries. To migrate from the old JSON file, move its entries under the top-level `queries` key and remove `server.queries` and the `-queries` flag.

| Field | Meaning |
| --- | --- |
| `type` | Resource type the request must target, such as `Patient`. An unknown name or mismatched type returns HTTP 400. |
| `rename` | Optional map from incoming parameter names to search parameter names. Other parameters pass through. |
| `params` | Optional map of fixed search values. These override caller values after renaming. Quote values such as `"true"` to make the string type explicit. |

With the example above, `GET /Patient?_query=active-patients&surname=Lee&active=false` searches for `family=Lee&active=true`. Searches run locally. Bundle links expose the effective parameters, so keep secrets out of them.

## Validation

Set `validation.mode` to choose when checks run. With `off`, the server skips loading profiles, packages and services.

| Mode | Effect |
| --- | --- |
| `off` (default) | Disable validation, including `$validate`. |
| `manual` | Enable `POST /Type/$validate` only. Completed checks return HTTP 200 with findings and never save the resource. |
| `warn` | Also check POST and PUT writes. Save resources even when checks report errors. |
| `strict` | Also check writes. Reject error or fatal findings with HTTP 422. Warnings allow writes. |

If validation cannot run, both write modes block the write. The optional `validation.enabled` switch overrides the mode when false. When true, it defaults an omitted mode to `manual`.

### Local profiles

To require the [sample Patient profile](examples/profiles/patient.json), use this section in a configuration file at the repository root.

```yaml
validation:
  mode: strict
  directories:
    - examples/profiles
  profiles:
    Patient:
      - https://example.org/StructureDefinition/test-patient
```

All keys below belong under `validation`. Lists and maps default to empty.

| Key | Meaning |
| --- | --- |
| `directories` | List of directories relative to the YAML file or given as absolute paths. Startup scans each top level for JSON StructureDefinition, ValueSet and CodeSystem files. |
| `profiles` | Map of resource types to lists of canonical URLs or `url\|version` strings. Every listed profile applies to every resource of that type when validated. |
| `supportedProfiles` | STU3 only. List of alternative profile URLs advertised in metadata. Select individual profiles with `meta.profile`, as in the [ANW example](examples/anw.yaml). |
| `dynamic` | Default `false`. Let trusted clients register, change and delete definitions through resource writes. Changes last until restart. |
| `fhirPath` | Default `false`. Evaluate supported FHIRPath constraints in native profiles. |

Loading a profile makes it available for selection. To apply it, use `profiles`, the resource’s `meta.profile`, or the `profile` parameter on `$validate`. All selected profiles apply together.

#### Profile validation

With the strict configuration above, the sample profile requires a family name on every Patient name. Try a resource that lacks a family name. The first request checks it without storing it. The second attempts a write.

```sh
base=http://127.0.0.1:8080
patient='{"resourceType":"Patient","active":true,"name":[{"given":["Alex"]}]}'
curl -i "$base/Patient/\$validate" -H 'Content-Type: application/fhir+json' -d "$patient"
curl -i "$base/Patient" -H 'Content-Type: application/fhir+json' -d "$patient"
```

Expect HTTP 200 with an OperationOutcome from `$validate` and HTTP 422 from the rejected write. Neither request saves the Patient.

### Packages and services

These keys also belong under `validation`. No package downloads or service calls occur by default.

| Key | Default | Meaning |
| --- | --- | --- |
| `packages` | Empty list | Each entry needs a `name` and an exact `version`. See [US Core](examples/us-core.yaml). |
| `registry` | `https://packages.fhir.org` | Package registry base URL. |
| `cacheDir` | `devfhir/packages` under the OS user cache | Package storage. Relative paths resolve beside the YAML file. |
| `offline` | `false` | Require all packages and dependencies in the cache. Missing packages stop startup. This setting only controls package downloads. |
| `terminologyServer` | Unset | FHIR base URL for code validation when local expansion is incomplete. |
| `externalValidator` | Unset | FHIR base URL that receives the entire submitted resource for validation. |

Use only trusted services for the selected release. With `externalValidator`, omit `directories`, `packages`, `supportedProfiles` and `terminologyServer`, and leave `dynamic` and `fhirPath` disabled.

#### Optional FHIR services

Both clients use FHIR JSON, refuse redirects and limit responses to 4 MiB. A failed service call blocks writes in both `warn` and `strict` modes.

- **Terminology fallback** sends a Parameters resource to `POST /ValueSet/$validate-code` when a required or extensible binding cannot be expanded locally. The request includes the ValueSet URL, optional version and submitted code, Coding or CodeableConcept. The service must return a boolean `result`.
- **External validation** sends the entire resource to `POST /Type/$validate` once per selected profile, or once if none was selected. The service manages its own profiles and terminology and must return HTTP 200 with an OperationOutcome. Never point it back to the calling server.
