#!/usr/bin/env bash
# Stamps a version (e.g. 0.2.3) into the platform metadata before a release
# build. CI runs this on a throwaway checkout; the result is never committed.
# The Go binary gets its version from -ldflags (see Taskfile.yml VERSION).
set -euo pipefail
v="${1:?usage: scripts/set-version.sh 0.2.3}"
[[ "$v" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "not a version: $v" >&2; exit 1; }
cd "$(dirname "$0")/.."
sedi() { if sed --version >/dev/null 2>&1; then sed -i "$@"; else sed -i '' "$@"; fi; }
for f in build/darwin/Info.plist build/darwin/Info.dev.plist; do
  sedi -E "s#(<key>CFBundle(Short)?VersionString?</key><string>)[^<]*#\1$v#g; s#(<key>CFBundleVersion</key><string>)[^<]*#\1$v#" "$f"
done
sedi -E "s#(\"(file_version|product_version|FileVersion|ProductVersion)\": \")[^\"]*#\1$v#g" build/windows/info.json
sedi -E "s#(assemblyIdentity type=\"win32\" name=\"io.github.dk253.pipewrench\" version=\")[^\"]*#\1$v.0#" build/windows/wails.exe.manifest
sedi -E "s#(!define INFO_PRODUCTVERSION \")[^\"]*#\1$v#" build/windows/nsis/wails_tools.nsh
sedi -E "s#^(  version: \")[^\"]*#\1$v#" build/config.yml
sedi -E "s#([[:space:]]Version=\")[0-9.]+(\")#\1$v.0\2#" build/windows/msix/app_manifest.xml build/windows/msix/template.xml
echo "stamped $v"
