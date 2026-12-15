.PHONY: all build windows linux test clean icon
all: build

build:
	CGO_ENABLED=0 go build -o badcrab ./cmd/badcrab

windows:
	mkdir -p dist
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "-s -w" -o dist/badcrab-windows-amd64.exe ./cmd/badcrab
	GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -ldflags "-s -w" -o dist/badcrab-windows-arm64.exe ./cmd/badcrab

linux:
	mkdir -p dist
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "-s -w" -o dist/badcrab-linux-amd64 ./cmd/badcrab

test:
	go vet ./... && go test ./...

clean:
	rm -rf dist badcrab badcrab.exe

# Regenerate the embedded Windows icon/version resources (needs: go install github.com/tc-hib/go-winres@latest)
icon:
	cd assets && go-winres make --arch amd64,arm64 --in winres.json --out ../cmd/badcrab/rsrc
