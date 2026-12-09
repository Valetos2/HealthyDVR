#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
if [[ "$(uname -s)" != Darwin || "$(uname -m)" != arm64 ]]; then
  echo "This bundle builder requires macOS on Apple Silicon." >&2
  exit 1
fi
version=$(python3 -c 'import json; print(json.load(open("project.json"))["version"])')
grep -Fq "const version = \"$version\"" source/main.go
app="$PWD/dist/HealthyDVR.app"
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
(
  cd source
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags '-s -w' -o "$app/Contents/MacOS/HealthyDVR" .
)
chmod 755 "$app/Contents/MacOS/HealthyDVR"
python3 - "$app" "$version" <<'PY'
import plistlib, pathlib, sys
app=pathlib.Path(sys.argv[1])
v=sys.argv[2]
with (app/'Contents/Info.plist').open('wb') as f:
    plistlib.dump({
        'CFBundleIdentifier':'com.valetos2.healthydvr',
        'CFBundleName':'HealthyDVR',
        'CFBundleDisplayName':'HealthyDVR',
        'CFBundleExecutable':'HealthyDVR',
        'CFBundleIconFile':'HealthyDVR.icns',
        'CFBundlePackageType':'APPL',
        'CFBundleShortVersionString':v,
        'CFBundleVersion':v,
        'LSMinimumSystemVersion':'12.0',
        'LSUIElement':True,
        'NSHighResolutionCapable':True,
        'NSLocalNetworkUsageDescription':'HealthyDVR needs access to your DVR/NVR on the local network to display cameras and recordings.'
    }, f)
PY
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
python3 scripts/macos-icon.py "$tmp/HealthyDVR.iconset"
/usr/bin/iconutil -c icns "$tmp/HealthyDVR.iconset" -o "$app/Contents/Resources/HealthyDVR.icns"
/usr/bin/plutil -lint "$app/Contents/Info.plist"
/usr/bin/codesign --force --sign - "$app"
/usr/bin/codesign --verify --strict --verbose=2 "$app"
/usr/bin/file "$app/Contents/MacOS/HealthyDVR" | grep -q 'arm64'
echo "$app"
