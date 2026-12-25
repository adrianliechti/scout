#!/bin/bash
# Experimental device linker for the standalone macOS Command Line Tools.
# Import only the public frameworks used by the equivalent Catalyst build.
# The device objects themselves must be compiled for iOS, never for Catalyst.
set -euo pipefail
out=build/device
link="$out/link"
mkdir -p "$link"
xcrun nm -um build/imports/Scout | awk -v folder="$link" '
    $1 == "(undefined)" && $(NF-1) == "(from" {
        lib = substr($NF, 1, length($NF)-1)
        sym = $(NF-2)
        if (lib == "libSystem") path[lib] = "/usr/lib/libSystem.B.dylib"
        else if (lib == "libobjc") path[lib] = "/usr/lib/libobjc.A.dylib"
        else if (lib ~ /^(AVFoundation|AVFAudio|CoreMedia|CoreVideo|VideoToolbox|CoreFoundation|CoreGraphics|Foundation|QuartzCore|Security|UIKit)$/)
            path[lib] = "/System/Library/Frameworks/" lib ".framework/" lib
        else { print "Unexpected import from " lib > "/dev/stderr"; exit 1 }
        symbols[lib] = symbols[lib] (symbols[lib] ? ", " : "") sym
    }
    END {
        for (lib in path) {
            file = folder "/" lib ".tbd"
            print "--- !tapi-tbd" > file
            print "tbd-version: 4" > file
            print "targets: [ arm64-ios ]" > file
            print "install-name: " path[lib] > file
            print "exports:" > file
            print "  - targets: [ arm64-ios ]" > file
            print "    symbols: [ " symbols[lib] " ]" > file
            print "..." > file
        }
    }'
xcrun ld -arch arm64 -platform_version ios "$1" "$(xcrun --sdk macosx --show-sdk-version)" \
    -dead_strip -Z "${@:3}" "$out/engine.a" \
    "$(xcrun clang -print-resource-dir)/lib/darwin/libclang_rt.ios.a" \
    "$link"/{UIKit,Foundation,CoreFoundation,CoreGraphics,QuartzCore,Security,AVFoundation,AVFAudio,CoreMedia,CoreVideo,VideoToolbox,libobjc,libSystem}.tbd \
    -o "$2"
