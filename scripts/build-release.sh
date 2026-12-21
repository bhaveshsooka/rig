#!/bin/sh
# Build rig for every supported platform into dist/, plus checksums.
# Used by the release workflow; also runs locally. Symbols are kept so
# vulnerability scanners (govulncheck -mode=binary) can see what is inside.
#
#   scripts/build-release.sh v0.1.0
set -eu

version=${1:?usage: $0 <version, e.g. v0.1.0>}
targets="linux/amd64 linux/arm64 windows/amd64"

rm -rf dist
mkdir dist
for target in $targets; do
  os=${target%/*}
  arch=${target#*/}
  name="rig_${version#v}_${os}_${arch}"
  exe=rig
  [ "$os" = windows ] && exe=rig.exe

  mkdir "dist/$name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch \
    go build -trimpath -ldflags "-X main.version=$version" -o "dist/$name/$exe" .
  cp README.md LICENSE "dist/$name/"

  if [ "$os" = windows ]; then
    (cd dist && zip -qr "$name.zip" "$name")
  else
    tar -C dist -czf "dist/$name.tar.gz" "$name"
  fi
  rm -rf "dist/$name"
done

(cd dist && sha256sum -- * > checksums.txt)
ls -1 dist
