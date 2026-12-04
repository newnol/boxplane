# syntax=docker/dockerfile:1

# ---------- build stage ----------
FROM golang:1.25-bookworm AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/boxplane ./cmd/boxplane

# ---------- runtime stage ----------
FROM debian:bookworm-slim

# ca-certificates: provider adapters (dockercloud, differently) make HTTPS calls
# to public APIs; without it TLS verification fails with x509 errors.
# curl: the HEALTHCHECK below runs curl, which bookworm-slim does not ship.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/boxplane /usr/local/bin/boxplane
COPY web /app/web

ENV BOXPLANE_ADDR=":8080"
WORKDIR /app
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD curl -fsS http://localhost:8080/healthz || exit 1

ENTRYPOINT ["/usr/local/bin/boxplane"]
