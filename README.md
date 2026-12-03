# Photo Finder (Home Star Staging)

A small offline app for browsing, searching and exporting a staging photo library kept on a USB drive.
It runs on the person's own computer, needs no install and no internet, and never sends photos anywhere.

## How it works

The drive looks like this:

```
START HERE.html          instructions for the person using the drive
Photo Finder.exe         Windows launcher (double-click)
HSS/
  Photos/<property>/     the photos
  Reports/               delivery records
  App/                   UI (index.html), search data, previews, programs, Mac launcher
```

Double-clicking **Photo Finder** starts a tiny web server in the background (bound to 127.0.0.1 only),
opens the browser, and exits. No terminal window stays open. The server turns itself off about a
minute after the last browser tab closes (the page pings it every 20 seconds), or when **Close app** is
clicked.

The page can also be opened directly as a file (`HSS/App/index.html`) for basic search and original
downloads; the server adds social-media exports, image copy, Show in Finder/Explorer, and
collections saved on the drive.

## Adding photos and AI tagging

**Add photos** copies photos into `HSS/Photos/<date-address>/` and records them in `HSS/App/added.js`
(merged with `data.js` by the page). Exact duplicates are recognized by md5 (`data.js` thumbnails are named by
the delivered file's md5; `App/fingerprints.json` maps the md5 of each file as it is on the drive now).
Near-duplicates use a 64-bit dHash compared with the `dhash` column of `Reports/Photo list.csv`.

Tagging uses the person's own Claude API key, kept in the per-user config folder
(`%APPDATA%\HSS Photo Finder` / `~/Library/Application Support/HSS Photo Finder`), never on the drive and
never sent back to the browser. Every result is appended to `App/tags.jsonl` keyed by md5, so nothing is
tagged twice. Spending is tracked per month against a limit set in Settings.

## Updates

On start, the server checks this repo's latest GitHub release. If it is newer than `HSS/App/version.json`,
the page shows an **Update now** bar. Updating downloads `update.zip`, checks it against the signed
`manifest.json` (ed25519; public key in `pubkey.go`, private key kept off-repo by the publisher), swaps in
only app files (UI, assets, programs, START HERE), and restarts. Photos, search data, previews and
collections are never touched. Offline computers simply never see the bar.

## Build and release

```bash
scripts/build.sh                       # -> build/drive (same layout as the drive)
scripts/install-to-drive.sh "/Volumes/HSS LEGENDS"   # copy a build straight onto a drive
# publish an update to every drive:
#   1. bump VERSION and add a line to CHANGES.md, commit
#   2. scripts/release.sh "What changed, in one sentence people will see"
```

Requires Go 1.26 and macOS (for `lipo`, `sips`, `iconutil`). The Windows icon resource is
`rsrc_windows_amd64.syso` (made with go-winres from `winres/icon-256.png`).
