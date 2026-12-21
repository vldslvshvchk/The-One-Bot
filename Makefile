APP_NAME := the-one-bot
VERSION  ?= dev
LDFLAGS  := -s -w -X main.Version=$(VERSION)
CMD      := ./cmd/the-one-bot
DIST     := dist

.PHONY: all test vet build build-all clean

all: vet test build

test:
	go test -v ./...

vet:
	go vet ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(APP_NAME) $(CMD)

build-all: clean
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(APP_NAME)-linux-mipsle $(CMD)
	CGO_ENABLED=0 GOOS=linux GOARCH=mips   GOMIPS=softfloat go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(APP_NAME)-linux-mips $(CMD)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64  go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(APP_NAME)-linux-arm64 $(CMD)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm    GOARM=7 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(APP_NAME)-linux-armv7 $(CMD)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64  go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(APP_NAME)-linux-amd64 $(CMD)

clean:
	rm -rf bin $(DIST)
