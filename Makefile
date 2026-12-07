.PHONY: build web test race lint smoke clean docker

BINARY := bin/yambrouter

build: web
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BINARY) ./cmd/server

web:
	cd web && bun install && bun run build

test:
	go test ./...

race:
	go test -race ./...

lint:
	go vet ./...
	cd web && bun run lint

# 进程级冒烟测试：真实二进制 + 真实 HTTP + 真实上游。
# 覆盖单元测试看不到的问题：启动顺序、路由注册、插件加载、静态资源与重启恢复。
smoke: build
	sh scripts/smoke/run.sh $(BINARY)

clean:
	rm -rf bin/yambrouter web/dist

docker:
	docker build -t yambrouter:latest .
