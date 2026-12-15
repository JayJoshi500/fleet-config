# syntax=docker/dockerfile:1
# Build from the repository root:  docker build -f cmd/agent/Dockerfile -t fleet-agent:local .
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
# go.sum is generated here if it is not committed yet (see README).
RUN go mod tidy \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/agent ./cmd/agent \
 && mkdir -p /out/data

FROM scratch
COPY --from=build /out/agent /agent
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
ENV STATE_DIR=/state
EXPOSE 9100
ENTRYPOINT ["/agent"]
