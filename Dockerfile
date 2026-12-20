FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY internal/validation/ ./internal/validation/
COPY catalogs/ ./catalogs/
COPY cmd/devfhir/ ./cmd/devfhir/
RUN mkdir /cache
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /devfhir ./cmd/devfhir

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /devfhir /devfhir
COPY --from=build --chown=65532:65532 /cache/ /cache/
ENV XDG_CACHE_HOME=/cache
USER 65532:65532
EXPOSE 8080
ENV DEVFHIR_HOST=0.0.0.0
ENTRYPOINT ["/devfhir"]
