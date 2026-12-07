# The Argus server with the embedded web app. The runner is not part of the image:
# it runs on the devices as a plain binary.

FROM docker.io/library/node:24-alpine AS web
WORKDIR /src/web
RUN npm install --global pnpm@12.18.0
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM docker.io/library/golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/argus-server ./cmd/argus-server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/argus-server /argus-server
EXPOSE 8080
# Numeric, so Kubernetes can verify runAsNonRoot. 65532 is the nonroot user of the base image.
USER 65532:65532
ENTRYPOINT ["/argus-server"]
