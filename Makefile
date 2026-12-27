.PHONY: build test test-ui test-net stage

GOARCH ?= amd64

build:
	mkdir -p build
	CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) go build -trimpath -buildvcs=false -ldflags="-s -w" -o build/pool .

test:
	go vet ./...
	go test -race -count=1 ./...
	sh -n pkg/etc/init.d/svcpool
	sh -n pkg/etc/svcpool/guard
	sh -n pkg/etc/svcpool/rollback

test-ui:
	sh tests/ui.sh

test-net:
	bash tests/direct.sh
	sh tests/netns.sh

# Build a fresh staging directory. Never install into a running system.
stage: build
	mkdir build/rootfs
	install -Dm755 build/pool build/rootfs/etc/svcpool/pool
	install -Dm600 examples/config.json build/rootfs/etc/svcpool/config.json
	install -Dm755 pkg/etc/svcpool/guard build/rootfs/etc/svcpool/guard
	install -Dm755 pkg/etc/svcpool/rollback build/rootfs/etc/svcpool/rollback
	install -Dm755 pkg/etc/init.d/svcpool build/rootfs/etc/init.d/svcpool
	install -Dm644 pkg/usr/lib/lua/luci/controller/svcpool.lua build/rootfs/usr/lib/lua/luci/controller/svcpool.lua
	install -Dm644 pkg/usr/lib/lua/luci/view/svcpool.htm build/rootfs/usr/lib/lua/luci/view/svcpool.htm
	install -Dm755 pkg/etc/init.d/ceac-route build/rootfs/etc/init.d/ceac-route
	install -Dm755 pkg/etc/ceac-route/rules build/rootfs/etc/ceac-route/rules
