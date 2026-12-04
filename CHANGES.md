# Changes

## 1.1.3 (2026-12-03)
- Photo Finder remembers how you like it: sort order (e.g. Group by property), photo size, export
  options and whether "More filters" is open are saved on the drive (`HSS/App/prefs.json`) and come
  back next time. Searches and filters always start fresh.

## 1.1.2 (2026-12-03)
- The app's version number is shown at the bottom of the page.

## 1.1.1 (2026-12-03)
- Mac: the app is now properly signed, so macOS remembers "Allow" for the drive instead of asking
  every time it opens (it asks once more after each update).

## 1.1.0 (2026-12-03)
- **Add photos**: drag in photos or a folder, pick an existing home or enter a new address/date; photos are
  copied into `HSS/Photos/<date-address>/` with the library's naming, previews made, searchable right away
  by address, city and date.
- Duplicate protection before anything is copied or paid for: exact copies (either the delivered file or
  the file as it is on the drive, via `App/fingerprints.json`) are skipped; near-duplicates (e.g. a resized
  Instagram copy) are flagged with a side-by-side preview and left unticked; repeats within one import are
  skipped; iPhone HEIC files get a how-to-fix message.
- **AI tagging** with the person's own Claude API key (Haiku 5.5, same prompt and schema as the original
  library): "N new photos aren't tagged yet · Tag now · about $X" bar, live progress, Stop. Each result is
  saved immediately (`App/tags.jsonl`, keyed by md5) so a photo is never paid for twice.
- **Settings**: Claude key (tested before saving, stored only on the computer, never on the drive or in the
  browser), monthly spending limit (default $10) with spent-this-month.
- "Recently added" sort; "not tagged yet" badge.

## 1.0.0 (2026-12-03)
- First release for Home Star Staging.
- Real double-click apps: `Photo Finder.exe` (Windows, no console window) and `Photo Finder (Mac).app`.
  They start the server in the background, open the browser, and exit.
- Server shuts itself off after the last tab closes; **Close app** button; "Photo Finder has closed" notice.
- Signed self-updates from GitHub releases (**Update now** bar, Help › Check for updates).
- Home Star Staging branding (logo, house blue / star red, white).
- New drive layout: START HERE.html + Photo Finder.exe + HSS/{Photos,Reports,App}.
- Error dialogs instead of console messages; log in HSS/App/log.txt.
