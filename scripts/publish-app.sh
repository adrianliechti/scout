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
if ! grep -Fqx "$sha  ${archive##*/}" "$(dirname "$archive")/scout-app_checksums.txt"; then
  echo "$archive does not match the GoReleaser checksum" >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

case "${archive##*/}" in
  "scout-app_${version}_macOS_arm64.zip")
    repo=homebrew-tap
    path=Casks/scout-app.rb
    bundle_id=com.adrianliechti.scout
    pin=$(cat "$(dirname "$0")/macos-release-identity")
    [[ "$pin" =~ ^[0-9a-fA-F]{40}$ ]] || exit 1
    identifier="identifier \"$bundle_id\""
    requirement="$identifier and certificate leaf = H\"$pin\""
    /usr/bin/ditto -x -k "$archive" "$work"
    if [[ $version == *-SNAPSHOT-* ]]; then
      /usr/bin/codesign --verify --strict -R="$identifier" "$work/Scout.app"
    else
      /usr/bin/codesign --verify --strict -R="$requirement" "$work/Scout.app"
    fi
    cat <<EOF
cask "scout-app" do
  version "$version"
  sha256 "$sha"

  url "$url"
  name "Scout"
  desc "Tabbed browser powered by Scout"
  homepage "$homepage"

  depends_on arch: :arm64
  depends_on macos: :tahoe

  app "Scout.app"

  # Check the installed app before clearing its quarantine flag.
  postflight_steps do
    run "/usr/bin/codesign",
        args: ["--verify", "--strict", '-R=$requirement', "{{appdir}}/Scout.app"]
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
