#!/bin/sh
# Reproduce the Linux font fallback used by the Chrome comparisons.
# Only the tests read this directory. Nothing is installed on the system.
set -eu
cd "$(dirname "$0")"
if [ -e reference-fonts ]; then
    echo "test/reference-fonts already exists. Remove it to fetch the fonts again."
    exit 0
fi
tmp=$(mktemp -d .reference-fonts.XXXXXX)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/fonts"

fetch() {
    echo "Fetching $2"
    curl -fsSL --retry 2 "https://deb.debian.org/debian/pool/main/f/$1.deb" -o "$tmp/package.deb"
    if command -v sha256sum >/dev/null; then
        echo "$3  $tmp/package.deb" | sha256sum -c -
    else
        echo "$3  $tmp/package.deb" | shasum -a 256 -c -
    fi
    ar -p "$tmp/package.deb" data.tar.xz >"$tmp/data.tar.xz"
    tar -xJOf "$tmp/data.tar.xz" "./usr/share/fonts/$2" >"$tmp/fonts/${2##*/}"
    test -s "$tmp/fonts/${2##*/}"
}

# SHA-256 from https://packages.debian.org/bookworm/all/<package>/download
fetch fonts-dejavu/fonts-dejavu-core_2.37-6_all truetype/dejavu/DejaVuSans.ttf \
    8892669e51aab4dc56682c8e39d8ddb7d70fad83c369344e1e240bf3ca22bb76
fetch fonts-noto-color-emoji/fonts-noto-color-emoji_2.042-0+deb12u1_all truetype/noto/NotoColorEmoji.ttf \
    a5ab0f69c7938423862320d9aca5dd187b3fd879d6a9a57dd52e17c3fa8d2751
fetch fonts-tlwg/fonts-tlwg-loma-otf_0.7.3-1_all opentype/tlwg/Loma.otf \
    a775452dfa77de3176bbb2b06f1fa61d5a95177a74a460a768ae82940e9407fc
fetch fonts-wqy-zenhei/fonts-wqy-zenhei_0.9.45-8_all truetype/wqy/wqy-zenhei.ttc \
    cfed2c29164ff2f133e40ed2046610b172b8618d174840936ac4ec9b6fd668e7
mv "$tmp/fonts" reference-fonts
