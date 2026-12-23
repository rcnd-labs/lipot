APP := lipot

# 상위 폴더의 go.work 를 쓰지 않는다. rcnd-go 은 go.mod 의 require 로만 참조한다.
export GOWORK := off

.PHONY: help build run test vet fmt fmt-check no-replace check fix-check dist clean

help:
	@echo "targets: build run test vet fmt check fix-check dist clean"
	@echo "run ARGS: make run ARGS=\"--configName app-local\""

build:
	go build -o bin/ ./cmd/...

run:
	go run ./cmd/$(APP) $(ARGS)

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w cmd internal

fmt-check:
	@out="$$(gofmt -l cmd internal)"; if [ -n "$$out" ]; then echo "gofmt 필요:"; echo "$$out"; exit 1; fi

# go.mod 에 replace 가 있으면 실패한다. (rcnd-go 을 함께 고칠 때의 replace 는 go.local.mod 에 둔다)
no-replace:
	@! grep -nE '^[[:space:]]*replace[[:space:]]' go.mod || { echo "go.mod 에 replace 가 있다. go.local.mod 로 옮긴다"; exit 1; }

check: no-replace build vet fmt-check test

# go fix 로 고칠 부분이 있는지 확인만 한다.
fix-check:
	@out="$$(go fix -diff ./...)"; if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

# 배포 대상 실행 파일을 dist/ 에 만든다.
dist:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/linux_amd64/ ./cmd/...
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o dist/linux_arm64/ ./cmd/...

clean:
	rm -rf bin dist
