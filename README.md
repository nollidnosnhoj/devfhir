# devfhir

A Go 1.22+ JSON FHIR server for small, synthetic test datasets. Run from this directory.

```sh
go run ./cmd/devfhir -queries queries.json
```

The default listener is 127.0.0.1:8080. Use `-addr` to change it. There is no authentication or TLS. Keep this server local and use synthetic data only. Go MemDB stores all documents and revisions in memory until the process exits. Searches scan the selected resource type.

Each base path has independent data and a release-specific catalog. Use `/stu3`, `/r4` or `/r5`. Append `/metadata` to inspect capabilities.

```sh
base=http://127.0.0.1:8080/r4
curl -i -X PUT "$base/Patient/p1" -H 'Content-Type: application/fhir+json' \
  -d '{"resourceType":"Patient","id":"p1","active":true,"name":[{"family":"Lee","given":["Alex"]}]}'
curl "$base/Patient?_query=active-patients&surname=Le"
curl "$base/Patient/_search" -d 'given=alex&_count=10'
curl "$base/Patient/p1/_history"
```

## Supported interactions

- POST Type, GET/PUT/DELETE Type/id, GET Type/id/_history/version, and GET Type[/id]/_history. PUT requires the body ID to match. POST assigns an ID. Writes maintain meta.versionId and meta.lastUpdated. Use If-Match for optimistic locking.
- POST a batch or transaction Bundle at the release base. Supported entries are POST Type and GET, PUT or DELETE Type/id with relative URLs. Transactions run in input order and roll back on entry failure. References to entry fullUrl values are rewritten, including forward references. Batch entries commit individually after structural checks.
- GET Type or form-encoded POST Type/_search. Repeated filters use AND and comma-separated alternatives use OR. Examples include `identifier=urn:mrn|123`, `birthdate=ge2000`, `name:contains=lee`, `subject=Patient/p1`, `_id=p1`, and `_lastUpdated=ge2025-01-01`. URL-encode reserved characters.
- Single-field lexical sorting with `_sort=-birthdate`, `_count` (default 100), `_offset`, next links, `_summary=count`, and one-hop `_include=Observation:subject` or `_revinclude=Observation:subject`. Included resources do not increase the match total.

## Named queries

The optional JSON file maps names to query definitions. The supplied active-patients query maps surname to family and fixes active to true. Unmapped parameters pass through. Fixed parameters replace caller values with the same key. Local result links expose the effective search. Avoid putting secrets in parameters.

To proxy a query, add an endpoint pointing at a trusted type search URL. For example, a second local server on port 8081 could receive this query.

```json
{
  "remote-patients": {
    "type": "Patient",
    "endpoint": "http://127.0.0.1:8081/r4/Patient",
    "params": {"active": "true"},
    "rename": {"surname": "family"}
  }
}
```

The proxy sends a GET with the mapped parameters. Query keys already present in the endpoint take precedence. It returns the upstream JSON and status, including upstream paging URLs. It does not forward inbound credentials or follow redirects. The endpoint is shared by all three releases, so use a compatible upstream. The default timeout is 10 seconds and the response limit is 16 MiB.

For Go extensions, register handlers before serving. A handler takes precedence over configuration and receives parameters without _query. It can use custom logic to build local filters. Returning an error produces a 400 OperationOutcome.

```go
s := devfhir.New()
s.Handlers["born-in"] = func(ctx context.Context, release, typ string, q url.Values) (url.Values, error) {
    year := q.Get("year")
    if typ != "Patient" || len(year) != 4 {
        return nil, fmt.Errorf("expected Patient and a four-digit year")
    }
    if _, err := time.Parse("2006", year); err != nil {
        return nil, err
    }
    q.Del("year")
    q.Set("birthdate", year)
    return q, nil
}
log.Fatal(http.ListenAndServe("127.0.0.1:8080", s))
```

## Scope and verification

This is a partial implementation. It checks resource type and update IDs but does not validate profiles, required elements, terminology or references. It does not convert between releases. XML, PATCH, conditional create/update/delete, chained and composite search, custom operations, subscriptions and full FHIRPath are outside this implementation. Dates use lexical comparisons and prefix matching without timezone normalization. Numeric comparisons omit implicit precision ranges and unit conversion. Search definitions can have partial path coverage. Unknown filters return 400. Request bodies are limited to 8 MiB.

The embedded catalog derives resource types and simple search paths from HL7 FHIR release bundles for [STU3](https://hl7.org/fhir/STU3/search.html), [R4](https://hl7.org/fhir/R4/search.html) and [R5](https://hl7.org/fhir/R5/search.html). Run `python3 generate.py` to refresh it from HL7. Normal builds use the checked-in JSON and need no Python.

```sh
go test -race ./...
go vet ./...
```
