package main

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nollidnosnhoj/devfhir"
	"github.com/nollidnosnhoj/devfhir/internal/testutil"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

func TestTraceExport(t *testing.T) {
	received := make(chan *collector.ExportTraceServiceRequest, 1)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/traces" || r.Header.Get("Content-Type") != "application/x-protobuf" {
			t.Errorf("unexpected OTLP request %s %s", r.URL.Path, r.Header.Get("Content-Type"))
		}
		body, err := io.ReadAll(r.Body)
		var req collector.ExportTraceServiceRequest
		if err != nil || proto.Unmarshal(body, &req) != nil {
			t.Error("invalid trace payload")
			w.WriteHeader(400)
			return
		}
		received <- &req
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer endpoint.Close()
	for k, v := range map[string]string{
		"OTEL_TRACES_EXPORTER": "otlp", "OTEL_SDK_DISABLED": "false", "OTEL_TRACES_SAMPLER": "always_on",
		"OTEL_EXPORTER_OTLP_ENDPOINT": endpoint.URL, "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "",
		"OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": "",
		"OTEL_SERVICE_NAME": "bronhouder-fhir", "OTEL_RESOURCE_ATTRIBUTES": "flow=self-flow",
		"OTEL_EXPORTER_OTLP_COMPRESSION": "none", "OTEL_EXPORTER_OTLP_TRACES_COMPRESSION": "none",
	} {
		t.Setenv(k, v)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	h, flush, err := traceHandler(ctx, devfhir.New())
	if err != nil {
		t.Fatal(err)
	}
	const traceID = "0123456789abcdef0123456789abcdef"
	const parentID = "1234567890abcdef"
	testutil.Call(t, h, "GET", "/Patient/private-id?private-query=1", "private-body", 404, "traceparent", "00-"+traceID+"-"+parentID+"-01")
	if err := flush(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-received:
		if strings.Contains(req.String(), "private-") {
			t.Fatal("request data leaked into trace")
		}
		rs := req.ResourceSpans[0]
		attrs := map[string]string{}
		for _, a := range rs.Resource.Attributes {
			attrs[a.Key] = a.Value.GetStringValue()
		}
		if attrs["service.name"] != "bronhouder-fhir" || attrs["flow"] != "self-flow" {
			t.Fatal(attrs)
		}
		span := rs.ScopeSpans[0].Spans[0]
		if hex.EncodeToString(span.TraceId) != traceID || hex.EncodeToString(span.ParentSpanId) != parentID || span.Name != "GET FHIR" {
			t.Fatal(span)
		}
		for _, a := range span.Attributes {
			if a.Key == "http.response.status_code" && a.Value.GetIntValue() == 404 {
				return
			}
		}
		t.Fatal("missing status")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestTraceOptIn(t *testing.T) {
	s := devfhir.New()
	for _, exporter := range []string{"", "none", "otlp"} {
		t.Setenv("OTEL_TRACES_EXPORTER", exporter)
		t.Setenv("OTEL_SDK_DISABLED", strconv.FormatBool(exporter == "otlp"))
		h, flush, err := traceHandler(t.Context(), s)
		if err != nil || flush != nil || h != s {
			t.Fatal("expected tracing disabled")
		}
	}
}
