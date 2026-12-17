#!/usr/bin/env bash
# Builds the release archives: for each platform, foreman (with the web app
# inside), foreman-agent and foreman-runner, the licence files, an example
# configuration and the Compose example; then SPDX SBOMs and SHA256SUMS.
#
#   VERSION=v1.2.3 scripts/release-build.sh -o dist linux/amd64 linux/arm64
#
# The web app must be built first (make web): it is embedded from
# internal/webui/dist. SBOM=require fails without syft (SYFT names it);
# otherwise SBOMs are skipped when syft is missing.
set -euo pipefail
out=dist
if [[ ${1:-} == -o ]]; then out=$2; shift 2; fi
platforms=("$@")
[[ ${#platforms[@]} -gt 0 ]] || platforms=(linux/amd64 linux/arm64)
version=${VERSION:?set VERSION, such as v1.2.3}
commit=${COMMIT:-$(git rev-parse HEAD 2>/dev/null || true)}
epoch=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct 2>/dev/null || date +%s)}
date=$(date -u -d "@$epoch" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$epoch" +%Y-%m-%dT%H:%M:%SZ)
file_version=${version#v}
file_version=${file_version//+/_}
syft=${SYFT:-$(command -v syft || true)}

if [[ ! -s internal/webui/dist/index.html ]]; then
  echo "internal/webui/dist has no web app: run make web first" >&2
  exit 1
fi
if [[ -z $syft && ${SBOM:-} == require ]]; then
  echo "SBOM=require, but syft is missing" >&2
  exit 1
fi

rm -rf "$out"
mkdir -p "$out"
for p in "${platforms[@]}"; do
  os=${p%/*} arch=${p#*/}
  name="foreman_${file_version}_${os}_${arch}"
  dir="$out/$name"
  mkdir -p "$dir"
  for c in foreman foreman-agent foreman-runner; do
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false \
      -ldflags "-s -w -buildid= -X main.version=$version -X main.commit=$commit -X main.date=$date" \
      -o "$dir/$c" "./cmd/$c"
  done
  cp LICENSE NOTICE "$dir/"
  cp deploy/compose.yaml "$dir/compose.yaml"
  go run ./cmd/foreman config > "$dir/foreman.example.yaml"
  # Reproducible archives: fixed order, owner and times.
  tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" \
    -C "$out" -czf "$out/$name.tar.gz" "$name" 2>/dev/null ||
    tar -C "$out" -czf "$out/$name.tar.gz" "$name" # BSD tar, for local builds
  if [[ -n $syft ]]; then
    "$syft" scan "dir:$dir" -q -o "spdx-json=$out/$name.spdx.json"
  fi
  rm -rf "$dir"
done
(cd "$out" && { command -v sha256sum >/dev/null && sha256sum ./*.tar.gz ./*.spdx.json 2>/dev/null || shasum -a 256 ./*.tar.gz ./*.spdx.json 2>/dev/null; } | sed 's# \./# #' > SHA256SUMS)
echo "built:"
ls -1 "$out"
