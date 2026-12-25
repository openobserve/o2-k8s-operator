#!/usr/bin/env bash
# Writes release-assets/{crds,install}.yaml with the operator image set to IMAGE, and
# release-assets/openobserve-k8s-operator-skill.zip, the skill with SKILL.md at the zip's root.
# Usage: scripts/release-assets.sh IMAGE
set -euo pipefail

image="${1:?usage: $0 IMAGE}"
root="$(cd "$(dirname "$0")/.." && pwd)"
out="${root}/release-assets"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

cp -R "${root}/manifests" "${root}/scripts" "$work/"
"$work/scripts/bundle-manifests.sh" "$image"
mkdir -p "$out"
cp "$work/manifests/crds.yaml" "$work/manifests/install.yaml" "$out/"
"${root}/scripts/skill-zip.sh" "$out/openobserve-k8s-operator-skill.zip"
echo "release-assets: wrote crds.yaml, install.yaml and openobserve-k8s-operator-skill.zip for ${image}" >&2
