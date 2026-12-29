#!/usr/bin/env bash
# Builds every program, then everything that can be packaged on Linux:
#   packaging/build.sh VERSION
# Programs go to dist/bin/OS-ARCH, finished downloads to dist/release.
set -euo pipefail
cd "$(dirname "$0")/.."
export VERSION=${1:?usage: packaging/build.sh VERSION}
[[ $VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "version must look like 1.2.3 or 1.2.3-beta.1" >&2; exit 1; }
nfpm=github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2
release=dist/release tools=$PWD/dist/tools
rm -rf dist/bin "$release"
mkdir -p "$release"
[[ -f internal/web/dist/index.html ]] || { echo "build the web app first: cd web && npm ci && npm run build" >&2; exit 1; }

GOBIN=$tools go install "$nfpm"
flags="-s -w -X github.com/asticore/videoplus/internal/server.Version=$VERSION"
export CGO_ENABLED=0
for target in linux/amd64 linux/arm64 linux/arm windows/amd64 windows/arm64 darwin/amd64 darwin/arm64; do
  os=${target%/*} arch=${target#*/} exe=
  [[ $os == windows ]] && exe=.exe
  GOOS=$os GOARCH=$arch GOARM=7 go build -trimpath -ldflags "$flags" -o "dist/bin/$os-$arch/videoplus$exe" ./cmd/videoplus
done
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$flags -H windowsgui" -o dist/bin/windows-amd64/videoplus-tray.exe ./cmd/videoplus-tray

packaging/ffmpeg.sh dist/ffmpeg

for arch in amd64 arm64 arm; do
  name=${arch/amd64/x64}
  export BINARY=dist/bin/linux-$arch/videoplus ARCH=${arch/%arm/arm7}
  tar --owner=0 --group=0 -czf "$release/videoplus-$VERSION-linux-$name.tar.gz" -C "dist/bin/linux-$arch" videoplus -C "$PWD/packaging/linux" videoplus.service
  # FFmpeg goes inside the packages. There is no such build for 32-bit ARM,
  # which asks the system for its own instead.
  config=dist/nfpm-$arch.yaml
  if [[ $arch == arm ]]; then
    cp packaging/linux/nfpm.yaml "$config"
  else
    sed -e "s|^contents:|contents:\n  - { src: dist/ffmpeg/linux-$arch/, dst: /usr/lib/videoplus, type: tree }|" \
      -e '/recommends:/s/, *recommends: \[[^]]*\]//' packaging/linux/nfpm.yaml >"$config"
  fi
  for kind in deb rpm; do
    "$tools/nfpm" package -f "$config" -p "$kind" -t "$release/videoplus-$VERSION-linux-$name.$kind"
  done
done
# What an installed Video Plus downloads to update itself: the program alone.
for bin in dist/bin/*/videoplus dist/bin/*/videoplus.exe; do
  target=$(basename "$(dirname "$bin")")
  gzip -9 -n -c "$bin" >"$release/videoplus-$VERSION-update-$target.gz"
done
build=$(git rev-list --count HEAD)
for arch in amd64 arm64; do
  packaging/synology/build.sh "$VERSION" "$build" "$arch" "dist/bin/linux-$arch/videoplus" "$release" "dist/ffmpeg/synology-$arch"
done
ls -lh "$release"
