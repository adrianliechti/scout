#!/bin/bash
# Xcode build phase: compile the Go engine for the current SDK.
set -euo pipefail
cd "$SRCROOT"
export PATH="$PATH:/opt/homebrew/bin:/usr/local/bin"
# Include the target in CC so Go caches device and simulator builds separately.
target="$ARCHS-apple-$LLVM_TARGET_TRIPLE_OS_VERSION${LLVM_TARGET_TRIPLE_SUFFIX:-}"
GOOS=ios GOARCH=arm64 CGO_ENABLED=1 CC="\"$(xcrun --find clang)\" -target $target -isysroot \"$SDKROOT\"" \
    go build -trimpath -buildmode=c-archive -ldflags='-s -w' -o "$DERIVED_FILE_DIR/engine.a" .
