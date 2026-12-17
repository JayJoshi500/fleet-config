.PHONY: tidy test vet run-api run-ui run-agent images deploy
tidy:      ; go mod tidy
vendor:    ; go mod vendor
deps:	   ; go mod tidy && go mod vendor
test:      ; go test ./...
vet:       ; go vet ./...
run-api:   ; .\scripts\run-api.bat
run-ui:    ; .\scripts\run-ui.bat
run-agent: ; .\scriptsrun-agent.bat
images:    ; ./scripts/build-images.sh
deploy:    ; ./scripts/deploy.sh
