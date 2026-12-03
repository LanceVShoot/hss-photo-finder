#!/bin/bash
# Publish a Photo Finder update. Every drive that's online picks it up ("Update now" bar).
#
#   1. bump VERSION (e.g. 1.0.0 -> 1.0.1) and add a line to CHANGES.md
#   2. scripts/release.sh "Short note people will see in the update bar"
#
#   scripts/release.sh --local OUTDIR "note"   build + sign the release files without publishing
#
# The release holds manifest.json (signed), manifest.sig and update.zip. Drives only install it if
# the signature matches the key in ~/.config/hss-photo-finder/release-signing.key.
set -euo pipefail
cd "$(dirname "$0")/.."
LOCAL=""
if [ "${1:-}" = "--local" ]; then LOCAL="$2"; shift 2; fi
NOTES="${1:?usage: release.sh [--local DIR] \"what changed\"}"
KEY="${PHOTO_FINDER_SIGNING_KEY:-$HOME/.config/hss-photo-finder/release-signing.key}"
[ -f "$KEY" ] || { echo "signing key not found: $KEY"; exit 1; }
V=$(tr -d ' \n' < VERSION)

./scripts/build.sh >/dev/null
OUT=${LOCAL:-build/release}
rm -rf "$OUT" && mkdir -p "$OUT" && OUT=$(cd "$OUT" && pwd)
STAGE=$(mktemp -d)
trap 'rm -rf "$STAGE"' EXIT

# drive layout -> manifest paths: HSS/App/x -> app/x ; top-level files -> drive/x
( cd build/drive
  find . -type f ! -name '.DS_Store' | sed 's#^\./##' | sort | while IFS= read -r f; do
    case "$f" in
      HSS/App/*) p="app/${f#HSS/App/}" ;;
      *)         p="drive/$f" ;;
    esac
    mkdir -p "$STAGE/$(dirname "$p")"; cp -p "$f" "$STAGE/$p"
  done )
( cd "$STAGE" && find . -type f | sed 's#^\./##' | sort | zip -X -q "$OUT/update.zip" -@ )

python3 - "$STAGE" "$OUT" "$V" "$NOTES" <<'PY'
import hashlib, json, os, sys, datetime
stage, out, v, notes = sys.argv[1:]
sha = lambda p: hashlib.sha256(open(p, "rb").read()).hexdigest()
files = []
for d, _, fs in os.walk(stage):
    for f in fs:
        p = os.path.join(d, f)
        files.append({"path": os.path.relpath(p, stage), "sha256": sha(p)})
files.sort(key=lambda x: x["path"])
m = {"app": "hss-photo-finder", "version": v, "date": datetime.date.today().isoformat(), "notes": notes,
     "zipSha256": sha(os.path.join(out, "update.zip")), "files": files}
open(os.path.join(out, "manifest.json"), "w").write(json.dumps(m, indent=1) + "\n")
print(f"manifest: {len(files)} files, version {v}")
PY
go run ./tools/sign sign "$KEY" "$OUT/manifest.json" > "$OUT/manifest.sig"
go run ./tools/sign verify "$(sed -n 's/^const releasePublicKey = "\(.*\)"/\1/p' pubkey.go)" "$OUT/manifest.json" "$OUT/manifest.sig"

if [ -n "$LOCAL" ]; then echo "release files in $OUT (not published)"; exit 0; fi

REPO=LanceVShoot/hss-photo-finder
export GH_TOKEN="${GH_TOKEN:-$(gh auth token --user LanceVShoot)}"
git diff --quiet && git diff --cached --quiet || { echo "commit your changes first"; exit 1; }
git tag -f "v$V" && git push -q origin HEAD "v$V" -f
gh release create "v$V" --repo "$REPO" --title "Photo Finder $V" --notes "$NOTES" \
  "$OUT/manifest.json" "$OUT/manifest.sig" "$OUT/update.zip"
echo "Published v$V. Drives will offer the update next time Photo Finder opens online."
