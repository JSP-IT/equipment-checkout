# syntax=docker/dockerfile:1
# The build stage runs on the build machine and cross-compiles, so multi-arch images need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
# Set by BuildKit for the platform being built. They must not have defaults: a default would win over that value.
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/equipment-checkout ./cmd/equipment-checkout \
 && mkdir -p /out/data

# A minimal image: the static binary, CA certificates and time zone data; no shell.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/equipment-checkout /usr/local/bin/equipment-checkout
COPY LICENSE THIRD_PARTY_LICENSES.txt /usr/share/doc/equipment-checkout/
COPY --from=build --chown=65532:65532 /out/data /data
ENV HOST=0.0.0.0 \
    PORT=8080 \
    DATABASE_PATH=/data/checkout.db
VOLUME /data
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD ["/usr/local/bin/equipment-checkout", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/equipment-checkout"]
CMD ["serve"]
