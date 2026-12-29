#!/usr/bin/env bash
# Downloads the FFmpeg that goes inside the packages: ffmpeg.sh OUT_DIR
# Every file is pinned by its SHA-256. To move to a newer FFmpeg, change the
# version and the sums together.
set -euo pipefail
out=$1
# Jellyfin's build, with hardware transcoding. It needs glibc 2.28 or newer.
jellyfin=8.1.3-1
# DSM's glibc is older than that, so the Synology package brings Ubuntu 20.04's
# along and starts FFmpeg with it. (Fully static builds crash, so are not used.)
glibc=2.31-0ubuntu9.18
libgcc=10.5.0-1ubuntu1~20.04

fetch() { # URL SHA256 FILE
  [[ -f $3 ]] || curl -fsSL --retry 5 --retry-all-errors -o "$3" "$1"
  echo "$2  $3" | sha256sum --quiet -c - || { rm -f "$3"; exit 1; }
}

cache=$out/download
mkdir -p "$cache"
base=https://github.com/jellyfin/jellyfin-ffmpeg/releases/download/v$jellyfin
for pair in amd64:linux64:b86dc023c64a5a9a410e6e3a938a970460214fae78f31c1553c9f88f1c289b6a arm64:linuxarm64:7bc8e8d0986f7f4693f63e9728570f671f07b6e21c05d5465dd7ce461d1631dc; do
  IFS=: read -r arch name sum <<<"$pair"
  file=$cache/jellyfin-$arch.tar.xz
  fetch "$base/jellyfin-ffmpeg_${jellyfin}_portable_$name-gpl.tar.xz" "$sum" "$file"
  mkdir -p "$out/linux-$arch"
  tar -xJf "$file" --no-same-owner -C "$out/linux-$arch" ffmpeg ffprobe
done

while read -r arch mirror libcsum gccsum; do
  dir=$out/synology-$arch root=$out/root-$arch
  rm -rf "$dir" "$root" && mkdir -p "$dir" "$root"
  fetch "$mirror/pool/main/g/glibc/libc6_${glibc}_$arch.deb" "$libcsum" "$cache/libc6-$arch.deb"
  fetch "$mirror/pool/main/g/gcc-10/libgcc-s1_${libgcc}_$arch.deb" "$gccsum" "$cache/libgcc-$arch.deb"
  dpkg-deb -x "$cache/libc6-$arch.deb" "$root"
  dpkg-deb -x "$cache/libgcc-$arch.deb" "$root"
  lib=$(dirname "$(find "$root" -name libc.so.6)")
  for name in libc.so.6 libm.so.6 libmvec.so.1 libdl.so.2 libpthread.so.0 librt.so.1 libresolv.so.2 libnss_files.so.2 libnss_dns.so.2 libgcc_s.so.1; do
    if [[ -e $lib/$name ]]; then cp -L "$lib/$name" "$dir/"; fi # libmvec is x64 only
  done
  cp -L "$lib"/ld-*.so "$dir/ld.so"
  for tool in ffmpeg ffprobe; do
    cp "$out/linux-$arch/$tool" "$dir/$tool.bin"
    cat >"$dir/$tool" <<WRAPPER
#!/bin/sh
# Starts $tool with the system libraries that came in this package.
d=\$(dirname "\$(readlink -f "\$0")")
exec "\$d/ld.so" --library-path "\$d" "\$d/$tool.bin" "\$@"
WRAPPER
    chmod 755 "$dir/$tool" "$dir/$tool.bin" "$dir/ld.so"
  done
  rm -rf "$root"
done <<'SUMS'
amd64 http://archive.ubuntu.com/ubuntu 1b2281aac4935dfea1f89dfc19e445fdbb45303202af60679ccb8bf035f081a0 4aa7b9c9f3225df65a750ae0ff5c890fc6108c82a609b3c5abd45d211838bf3c
arm64 http://ports.ubuntu.com/ubuntu-ports 4ff60d84ad78f3aa598297dc6966549fa6489f57599f197562ad91547f388da0 9638c0a04a540175e34314f51bc3c5709859c6f7690cb16f2deccbf8f5f1ecc6
SUMS

for dir in "$out"/{linux,synology}-{amd64,arm64}; do
  cp /usr/share/common-licenses/GPL-3 "$dir/FFmpeg-LICENSE.txt"
  echo "FFmpeg $jellyfin, GPL version 3. Source: https://github.com/jellyfin/jellyfin-ffmpeg/tree/v$jellyfin" >"$dir/FFmpeg-SOURCE.txt"
done
for arch in amd64 arm64; do
  chmod 755 "$out/linux-$arch/ffmpeg" "$out/linux-$arch/ffprobe"
  echo "ld.so and the lib*.so files are glibc $glibc and libgcc $libgcc from Ubuntu, under the LGPL and GPL. Source: https://launchpad.net/ubuntu/+source/glibc" >>"$out/synology-$arch/FFmpeg-SOURCE.txt"
done
