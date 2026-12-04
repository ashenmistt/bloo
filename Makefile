APP_NAME := Bloo
BUNDLE := $(APP_NAME).app
BIN_DIR := bin

.PHONY: build test app run clean

build:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/bloo ./cmd/bloo
	go build -o $(BIN_DIR)/blood ./cmd/blood

test:
	go test ./...

# app builds Bloo.app, an Info.plist-bearing bundle so macOS treats
# this as a real app: focus, Retina and ProMotion behave correctly,
# which they do not for a bare `go run` binary.
app: build
	rm -rf $(BUNDLE)
	mkdir -p $(BUNDLE)/Contents/MacOS
	mkdir -p $(BUNDLE)/Contents/Resources
	cp $(BIN_DIR)/bloo $(BUNDLE)/Contents/MacOS/bloo
	cp $(BIN_DIR)/blood $(BUNDLE)/Contents/MacOS/blood
	cp Info.plist $(BUNDLE)/Contents/Info.plist

run: app
	open $(BUNDLE)

clean:
	rm -rf $(BIN_DIR) $(BUNDLE)
