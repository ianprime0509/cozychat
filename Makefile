.PHONY: all check clean dev

all:
	cd internal/ui && vp build
	mkdir -p build
	go build -o build/cozychat ./cmd/cozychat

check:
	go test ./...
	test -z "$$(gofmt -l .)"
	cd internal/ui && vp check

clean:
	rm -rf build internal/ui/dist

dev:
	mkdir -p build
	go build -tags dev -o build/cozychat ./cmd/cozychat
	@trap 'kill $$backend $$frontend 2>/dev/null; exit' INT TERM; \
	./build/cozychat & backend=$$!; \
	(cd internal/ui && vp dev) & frontend=$$!; \
	wait
