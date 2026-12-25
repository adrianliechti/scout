#!/bin/bash
# Compile separate iOS and Mac Catalyst binaries from the same sources.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -z ${DEVELOPER_DIR:-} && -d /Applications/Xcode.app/Contents/Developer ]]; then
    export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
fi
minimum=$(plutil -extract MinimumOSVersion raw ui/Info.plist)
mode=${1:-device}
clt=false
case "$mode" in
    device)
        sdk=${IOS_SDK_PATH:-$(xcrun --sdk iphoneos --show-sdk-path 2>/dev/null || true)}
        if [[ -z "$sdk" ]]; then
            echo "No iPhoneOS SDK found. Using experimental Command Line Tools build for local testing." >&2
            clt=true
            sdk=$(xcrun --sdk macosx --show-sdk-path)
            # Only build a reference executable. Leave any running preview alone.
            ./tools/build.sh imports
        elif [[ ! -f "$sdk/System/Library/Frameworks/UIKit.framework/UIKit.tbd" ]] ||
             [[ "$(plutil -extract CanonicalName raw "$sdk/SDKSettings.plist" 2>/dev/null || true)" != iphoneos* ]]; then
            echo "IOS_SDK_PATH must point to Apple's iPhoneOS SDK." >&2
            exit 1
        fi
        target="arm64-apple-ios$minimum"
        platform=IOS
        ;;
    preview|imports)
        sdk=$(xcrun --sdk macosx --show-sdk-path)
        target="arm64-apple-ios$minimum-macabi"
        platform=MACCATALYST
        ;;
    *) echo "Usage: $0 [device|preview]" >&2; exit 2 ;;
esac

out=build/$mode
mkdir -p "$out"
# Include the target in CC so Go caches the two cgo builds separately.
clang=$(xcrun --find clang)
cc="\"$clang\" -target $target -isysroot \"$sdk\""
if $clt; then cc+=" -Wno-incompatible-sysroot"; fi
GOOS=ios GOARCH=arm64 CGO_ENABLED=1 CC="$cc" \
    go build -trimpath -buildmode=c-archive -ldflags='-s -w' -o "$out/engine.a" .

flags=(-target "$target" -isysroot "$sdk" -I"$out" -I. -O2 -fobjc-arc -fblocks -Wall -Werror=unguarded-availability-new)
if [[ "$platform" == MACCATALYST ]] || $clt; then
    flags+=(-iframework "$sdk/System/iOSSupport/System/Library/Frameworks"
            -isystem "$sdk/System/iOSSupport/usr/include")
fi
if $clt; then
    # CoreImage only needs the class declaration. Scout doesn't use OpenGL ES.
    mkdir -p "$out/include/OpenGLES"
    echo '@class EAGLContext;' > "$out/include/OpenGLES/EAGL.h"
    "$clang" "${flags[@]}" -Wno-incompatible-sysroot -I"$out/include" -c ui/main.m -o "$out/ui.o"
    "$clang" "${flags[@]}" -Wno-incompatible-sysroot -I"$out/include" -c ui/PageView.m -o "$out/page.o"
    "$clang" "${flags[@]}" -Wno-incompatible-sysroot -I"$out/include" -c ui/Media.m -o "$out/media.o"
    ./tools/clt-link.sh "$minimum" "$out/Scout"
else
    if [[ "$platform" == MACCATALYST ]]; then
        flags+=(-F"$sdk/System/iOSSupport/System/Library/Frameworks")
    fi
    "$clang" "${flags[@]}" ui/main.m ui/PageView.m ui/Media.m "$out/engine.a" -Wl,-dead_strip \
        -framework UIKit -framework Foundation -framework CoreFoundation -framework CoreGraphics \
        -framework AVFoundation -framework CoreMedia -framework VideoToolbox \
        -framework QuartzCore -framework Security -o "$out/Scout"
fi
xcrun vtool -show-build "$out/Scout" | grep -Eq "platform +$platform$"
xcrun dyld_info -validate_only "$out/Scout"
if [[ "$mode" == imports ]]; then exit 0; fi

# Stage new bundles from scratch to keep old profiles and signatures out.
stage=$(mktemp -d "$out/package.XXXXXX")
trap 'find "$stage" -depth -delete' EXIT
if [[ "$mode" == preview ]]; then
    app="$stage/ScoutPreview.app"
    info="$app/Contents/Info.plist"
    mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$stage/Scout.iconset"
    mv "$out/Scout" "$app/Contents/MacOS/"
    plutil -convert binary1 -o "$info" ui/Info.plist
    plutil -replace CFBundleIdentifier -string com.adrianliechti.scout.ios.preview "$info"
    plutil -replace CFBundleName -string ScoutPreview "$info"
    plutil -replace CFBundleDisplayName -string 'Scout Preview' "$info"
    plutil -replace CFBundleSupportedPlatforms.0 -string MacOSX "$info"
    plutil -remove LSRequiresIPhoneOS "$info"
    plutil -remove MinimumOSVersion "$info"
    plutil -insert LSMinimumSystemVersion -string 14.0 "$info"
    plutil -remove CFBundleIcons "$info"
    plutil -remove 'CFBundleIcons~ipad' "$info"
    plutil -insert CFBundleIconFile -string Scout.icns "$info"
    go run ./tools/icons.go "$stage/Scout.iconset"
    iconutil -c icns "$stage/Scout.iconset" -o "$app/Contents/Resources/Scout.icns"
else
    app="$stage/Payload/Scout.app"
    info="$app/Info.plist"
    mkdir -p "$app"
    mv "$out/Scout" "$app/"
    plutil -convert binary1 -o "$info" ui/Info.plist
    if [[ -n ${BUNDLE_ID:-} ]]; then
        plutil -replace CFBundleIdentifier -string "$BUNDLE_ID" "$info"
    fi
    go run ./tools/icons.go "$app"
fi
plutil -lint "$info"
codesign --force --sign - "$app"
codesign --verify --strict "$app"
if [[ "$mode" == device ]]; then
    # xtool signs its own copy with the Apple development profile at install time.
    ditto -c -k --norsrc --keepParent "$stage/Payload" "$stage/Scout.ipa"
    unzip -tq "$stage/Scout.ipa"
    mv "$stage/Scout.ipa" build/Scout.ipa
    echo "build/Scout.ipa (awaiting development signing)"
else
    dest="$out/ScoutPreview.app"
    if [[ -e "$dest" ]]; then mv "$dest" "$stage/previous.app"; fi
    mv "$app" "$dest"
    echo "$dest"
fi
