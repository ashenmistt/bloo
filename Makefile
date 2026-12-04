APP_NAME := Glide
BUNDLE := $(APP_NAME).app
BIN_DIR := bin

.PHONY: build test app run clean

build:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/glide ./cmd/glide
	go build -o $(BIN_DIR)/glided ./cmd/glided

test:
	go test ./...

# app builds Glide.app, an Info.plist-bearing bundle so macOS treats
# this as a real app: focus, Retina and ProMotion behave correctly,
# which they do not for a bare `go run` binary.
app: build
	rm -rf $(BUNDLE)
	mkdir -p $(BUNDLE)/Contents/MacOS
	mkdir -p $(BUNDLE)/Contents/Resources
	cp $(BIN_DIR)/glide $(BUNDLE)/Contents/MacOS/glide
	cp $(BIN_DIR)/glided $(BUNDLE)/Contents/MacOS/glided
	cp Info.plist $(BUNDLE)/Contents/Info.plist

run: app
	open $(BUNDLE)

clean:
	rm -rf $(BIN_DIR) $(BUNDLE)
