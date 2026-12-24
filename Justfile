# Build the carthing-ma daemon (BLE peripheral + local UI, UI embedded in the
# binary) for the Car Thing's armv7 userspace, and check the shared key is here.
# Go runs inside the official golang image, so the host only needs Docker.
prepare:
    @test -f carthing_ma.key || (echo "Missing carthing_ma.key: copy it from carthing-ma/peripheral/carthing_ma.key" && exit 1)
    docker run --rm --user "$(id -u):$(id -g)" \
      -v "{{justfile_directory()}}:/work" -w /work/app \
      -e GOOS=linux -e GOARCH=arm -e GOARM=7 -e CGO_ENABLED=0 \
      -e GOCACHE=/tmp/gocache -e GOPATH=/tmp/gopath \
      golang:1.24 go build -buildvcs=false -trimpath -ldflags "-s -w" -o /work/carthing-ma-armv7 .

run: prepare
    sudo ./build.sh

lint:
    pre-commit run --all-files

docker-qemu:
    docker run --rm --privileged multiarch/qemu-user-static --reset -p yes

docker-build: prepare
    docker build -t carthing-ma-firmware-builder .

docker-run: docker-build
    # IMAGE_VERSION must be forwarded or the override silently does nothing
    docker run --rm --privileged -e IMAGE_VERSION -v ./output:/work/output carthing-ma-firmware-builder:latest
