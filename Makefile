.PHONY: tidy test vet run-api run-ui run-agent images deploy
tidy:      ; go mod tidy
test:      ; go test ./...
vet:       ; go vet ./...
run-api:   ; SEED_DEMO=true DB_PATH=./.state/fleet.db go run ./cmd/api
run-ui:    ; API_UPSTREAM=http://localhost:8080 PORT=3000 go run ./cmd/ui
run-agent: ; DEVICE_ID=1 STATE_DIR=./.state/agent-1 POLL_INTERVAL=5s go run ./cmd/agent
images:    ; ./scripts/build-images.sh
deploy:    ; ./scripts/deploy.sh
