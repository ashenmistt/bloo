APP_NAME := Bloo
BUNDLE := $(APP_NAME).app
BIN_DIR := bin

# Sibling checkout of https://github.com/ghostty-org/ghostty — override
# with `make GHOSTTY_SRC=/path/to/ghostty libghostty-vt` if yours lives
# elsewhere. internal/vt/ghostty.go's cgo directives expect the built
# library at third_party/libghostty-vt (see libghostty-vt below).
GHOSTTY_SRC := ../ghostty
LIBGHOSTTY_VT := third_party/libghostty-vt/lib/libghostty-vt.a

.PHONY: build test app run clean libghostty-vt

# internal/vt/ghostty.go needs this built once (it isn't source, so it
# isn't checked in — see .gitignore). Requires a Zig toolchain matching
# $(GHOSTTY_SRC)/build.zig.zon's minimum_zig_version.
libghostty-vt:
	cd $(GHOSTTY_SRC) && zig build -Demit-lib-vt -Doptimize=fast \
		--prefix $(CURDIR)/third_party/libghostty-vt

build: $(LIBGHOSTTY_VT)
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/bloo ./cmd/bloo
	go build -o $(BIN_DIR)/blood ./cmd/blood

$(LIBGHOSTTY_VT):
	$(MAKE) libghostty-vt

test: $(LIBGHOSTTY_VT)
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
