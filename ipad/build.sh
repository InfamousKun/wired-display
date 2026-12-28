#!/bin/sh
# Builds ProDisplay.ipa for sideloading. Needs a Mac with Xcode; GitHub Actions has one.
set -eu
cd "$(dirname "$0")"
rm -rf build && mkdir -p build/Payload/ProDisplay.app
app=build/Payload/ProDisplay.app
xcrun -sdk iphoneos swiftc -O -swift-version 5 -parse-as-library -module-name ProDisplay \
  -target arm64-apple-ios15.0 -Xlinker -headerpad -Xlinker 0x4000 \
  App.swift Link.swift ScreenView.swift Wireless.swift -o "$app/ProDisplay"
cp Icon*.png "$app/"
plutil -convert binary1 -o "$app/Info.plist" Info.plist
# A placeholder signature; some sideloading tools mis-sign apps that have none.
codesign --force --sign - --timestamp=none "$app"
codesign --verify --strict "$app"
(cd build && zip -qry ../ProDisplay.ipa Payload)
echo "Built ipad/ProDisplay.ipa"
