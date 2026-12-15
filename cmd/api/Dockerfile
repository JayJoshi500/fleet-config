# syntax=docker/dockerfile:1
# Build from the repository root:  docker build -f cmd/api/Dockerfile -t fleet-api:local .
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
# go.sum is generated here if it is not committed yet (see README).
RUN go mod tidy \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api \
 && mkdir -p /out/data

FROM scratch
COPY --from=build /out/api /api
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
ENV DB_PATH=/data/fleet.db
EXPOSE 8080
ENTRYPOINT ["/api"]
