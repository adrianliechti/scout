#!/usr/bin/env bash
# GoReleaser calls this once per desktop ZIP. Its built-in publishers expect
# CLI binaries, while Scout needs an .app cask and a Start Menu shortcut.
set -euo pipefail

version=${1:?missing version}
tag=${2:?missing tag}
archive=${3:?missing archive}
homepage=https://github.com/adrianliechti/scout
url="$homepage/releases/download/$tag/${archive##*/}"
sha=$(shasum -a 256 "$archive" | awk '{print $1}')

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

case "${archive##*/}" in
  "scout-app_${version}_macOS_arm64.zip")
    repo=homebrew-tap
    path=Casks/scout-app.rb
    bundle_id=$(unzip -p "$archive" "Scout.app/Contents/Info.plist" |
      plutil -extract CFBundleIdentifier raw -o - -)
    cat <<EOF
cask "scout-app" do
  version "$version"
  sha256 "$sha"

  url "$url"
  name "Scout"
  desc "Tabbed browser powered by Scout"
  homepage "$homepage"

  depends_on arch: :arm64
  depends_on macos: :sonoma

  app "Scout.app"

  # Scout is not notarized. Limit the quarantine exception to this bundle.
  postflight_steps do
    run "/usr/bin/xattr", args: ["-dr", "com.apple.quarantine", "{{appdir}}/Scout.app"]
  end

  uninstall quit: "$bundle_id"
end
EOF
    ;;
  "scout-app_${version}_Windows_x86_64.zip")
    repo=scoop-bucket
    path=scout-app.json
    cat <<EOF
{
  "version": "$version",
  "description": "Tabbed browser powered by Scout",
  "homepage": "$homepage",
  "license": "MIT",
  "architecture": {
    "64bit": {
      "url": "$url",
      "hash": "$sha"
    }
  },
  "shortcuts": [["Scout.exe", "Scout"]],
  "post_install": "if ((Start-Process -FilePath (Join-Path \$dir 'Scout.exe') -ArgumentList '--register-browser' -Wait -PassThru).ExitCode -ne 0) { throw 'Could not register Scout as a browser' }",
  "pre_uninstall": "if ((Start-Process -FilePath (Join-Path \$dir 'Scout.exe') -ArgumentList '--unregister-browser' -Wait -PassThru).ExitCode -ne 0) { throw 'Could not unregister Scout' }"
}
EOF
    ;;
  *)
    echo "Unexpected Scout app archive: $archive" >&2
    exit 1
    ;;
esac > "$work/manifest"

if [[ ${DRY_RUN:-0} == 1 || $version == *-SNAPSHOT-* ]]; then
  cat "$work/manifest"
  exit 0
fi

: "${GITHUB_TOKEN:?GITHUB_TOKEN is required to publish $path}"
# Keep the token out of the remote URL and the checkout's Git configuration.
auth=(-c credential.helper= -c 'credential.helper=!f() { echo username=x-access-token; echo "password=$GITHUB_TOKEN"; }; f')
git "${auth[@]}" clone --quiet --depth 1 "https://github.com/adrianliechti/$repo.git" "$work/repo"
cd "$work/repo"
mkdir -p "$(dirname "$path")"
cp "$work/manifest" "$path"
git add "$path"
if ! git diff --cached --quiet; then
  git -c user.name="Adrian Liechti" -c user.email=adrian@localhost commit -m "scout-app $version"
  git "${auth[@]}" push origin HEAD
fi
