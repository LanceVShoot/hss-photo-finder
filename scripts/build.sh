#!/bin/bash
# Builds everything that goes on the drive into build/drive/, laid out exactly like the drive:
#   build/drive/START HERE.html
#   build/drive/Photo Finder.exe                      (Windows launcher, no console window)
#   build/drive/HSS/App/{index.html,version.json,assets/,bin/,Photo Finder (Mac).app}
# Install onto a drive with scripts/install-to-drive.sh, or publish with scripts/release.sh.
set -euo pipefail
cd "$(dirname "$0")/.."
V=$(tr -d ' \n' < VERSION)
OUT=build/drive
APP="$OUT/HSS/App"
MACAPP="$APP/Photo Finder (Mac).app"
rm -rf build && mkdir -p "$APP/bin" "$APP/assets" "$MACAPP/Contents/MacOS" "$MACAPP/Contents/Resources" build/tmp
LD="-s -w -X main.Version=$V"
export CGO_ENABLED=0

echo "Building Photo Finder $V"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$LD -H windowsgui" -o "$APP/bin/photofinder-windows.exe" .
cp "$APP/bin/photofinder-windows.exe" "$OUT/Photo Finder.exe"
GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "$LD" -o build/tmp/mac-arm64 .
GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "$LD" -o build/tmp/mac-amd64 .
lipo -create -output "$APP/bin/photofinder-mac" build/tmp/mac-arm64 build/tmp/mac-amd64
cp "$APP/bin/photofinder-mac" "$MACAPP/Contents/MacOS/Photo Finder"
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$LD" -o build/photofinder-linux-arm64 .   # for testing on the Pi

# Mac app bundle (hidden from the Dock; it only starts the server and opens the browser)
sed "s/__VERSION__/$V/g" macapp/Info.plist > "$MACAPP/Contents/Info.plist"
ICONSET=build/tmp/icon.iconset; mkdir -p $ICONSET
for s in 16 32 128 256 512; do
  sips -z $s $s macapp/icon-1024.png --out $ICONSET/icon_${s}x${s}.png >/dev/null
  sips -z $((s*2)) $((s*2)) macapp/icon-1024.png --out $ICONSET/icon_${s}x${s}@2x.png >/dev/null
done
iconutil -c icns $ICONSET -o "$MACAPP/Contents/Resources/icon.icns"

cp ui/index.html "$APP/index.html"
cp ui/assets/* "$APP/assets/"
printf '{"version": "%s"}\n' "$V" > "$APP/version.json"
cp "drive/START HERE.html" "$OUT/START HERE.html"
chmod 755 "$APP/bin/"* "$MACAPP/Contents/MacOS/Photo Finder"

# Sign the Mac app and server (ad-hoc: no Apple developer account needed). Go only gives them a
# placeholder signature named "a.out" and leaves the .app unsealed, so macOS can't remember the
# "allow access to files on a removable volume" answer and asks on every launch. With a real
# signature macOS remembers it until the program changes (one more ask after each update).
codesign --force --sign - --identifier com.homestarstaging.photofinder.server "$APP/bin/photofinder-mac"
codesign --force --sign - "$MACAPP"   # identifier comes from Info.plist: com.homestarstaging.photofinder
codesign --verify --strict "$APP/bin/photofinder-mac" "$MACAPP"
rm -rf build/tmp
echo "Built into $OUT:"
(cd $OUT && find . -type f | sort | sed 's/^/  /')
