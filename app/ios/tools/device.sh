#!/bin/bash
# Install or launch Scout on a paired iPhone or iPad. One connected by cable
# is preferred. Set UDID to choose between several.
set -euo pipefail
cd "$(dirname "$0")/.."
device=${UDID:-$(xcrun devicectl list devices --quiet --json-output - | python3 -c '
import json, sys
found = [d for d in json.load(sys.stdin)["result"]["devices"]
         if d["hardwareProperties"].get("deviceType") in ("iPhone", "iPad") and d["hardwareProperties"].get("reality") == "physical"
         and d["connectionProperties"].get("pairingState") == "paired"]
wired = [d for d in found if d["connectionProperties"].get("transportType") == "wired"]
choice = wired or found
if len(choice) != 1:
    names = ["  UDID=%s  %s" % (d["hardwareProperties"]["udid"], d["deviceProperties"].get("name")) for d in choice]
    sys.exit("\n".join(["Connect and unlock one iPhone or iPad, or choose one:"] + names))
print(choice[0]["hardwareProperties"]["udid"])')}

case ${1:-} in
install) xcrun devicectl device install app --device "$device" build/xcode/Build/Products/Release-iphoneos/Scout.app ;;
launch) xcrun devicectl device process launch --device "$device" com.adrianliechti.scout ;;
*) echo "Usage: $0 install|launch" >&2; exit 2 ;;
esac
