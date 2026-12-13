# The API image: the Argus server. The frontend is its own image, see web/Containerfile.
# The runner is not part of an image: it runs on the devices as a plain binary.

FROM docker.io/library/golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/argus-api ./cmd/argus-api

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.licenses="Elastic-2.0" \
      org.opencontainers.image.source="https://github.com/ostendorf-cloud/argus"
COPY --from=build /out/argus-api /argus-api
EXPOSE 8080
# Numeric, so Kubernetes can verify runAsNonRoot. 65532 is the nonroot user of the base image.
USER 65532:65532
ENTRYPOINT ["/argus-api"]
