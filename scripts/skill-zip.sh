#!/usr/bin/env bash
# Zips skills/openobserve-k8s-operator with SKILL.md at the zip's root and the files in name order.
# Unzip it into .claude/skills/openobserve-k8s-operator/ or ~/.claude/skills/openobserve-k8s-operator/.
# Usage: scripts/skill-zip.sh OUT.zip
set -euo pipefail

out="${1:?usage: $0 OUT.zip}"
root="$(cd "$(dirname "$0")/.." && pwd)"
skill="${root}/skills/openobserve-k8s-operator"
case "$out" in
  /*) ;;
  *) out="$(pwd)/${out}" ;;
esac

rm -f "$out"
cd "$skill"
find . -type f ! -name '.*' | LC_ALL=C sort | sed 's|^\./||' | TZ=UTC zip -q -X -D "$out" -@
