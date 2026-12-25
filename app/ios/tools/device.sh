#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."

# Login only parses the key locally. The first API request verifies its role.
status=$(./tools/xtool auth status)
if ! grep -q 'ASC key ID:' <<< "$status"; then
    echo 'Run ./tools/xtool auth login --mode key with an App Store Connect team API key first.' >&2
    exit 1
fi
devices=$(./tools/xtool devices --usb --no-wait | sed -n 's/^.*\[usb\]: //p')
if [[ -z "$devices" ]]; then
    echo 'Connect and unlock an iPhone or iPad and trust this Mac.' >&2
    exit 1
fi
args=(--usb)
if [[ -n ${UDID:-} ]]; then
    if ! grep -Fxq -- "$UDID" <<< "$devices"; then
        echo 'The specified UDID is not connected over USB. Run task devices.' >&2
        exit 1
    fi
    args+=(--udid "$UDID")
fi
case "${1:-install}" in
    install)
        ./tools/xtool ds devices list >/dev/null
        ./tools/build.sh device
        ./tools/xtool install "${args[@]}" build/Scout.ipa
        echo 'Tap Scout on the device to open it.'
        ;;
    launch)
        # xtool 1.26 prefixes the original bundle ID with the first issuer
        # component when it registers an app using an App Store Connect key.
        prefix=$(awk '/Issuer ID:/ {split($NF, id, "-"); print toupper(id[1])}' <<< "$status")
        bundle=$(unzip -p build/Scout.ipa Payload/Scout.app/Info.plist | plutil -extract CFBundleIdentifier raw -)
        ./tools/xtool launch "${args[@]}" "XTL-$prefix.$bundle"
        ;;
    *) echo "Usage: $0 [install|launch]" >&2; exit 2 ;;
esac
