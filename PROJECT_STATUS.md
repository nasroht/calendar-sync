# calendar-sync: Project Status & Implementation Plan

## Current State
- **Apple iCloud CalDAV (Phase 1):** ✅ VERIFIED
  - Target calendar: `Hjemme` (Href: `/1047470797/calendars/M2CD-1-1-9193264D-4D9E-4F09-B4AC-F8324036682F/`)
  - Read/Write permissions confirmed.
- **Google Calendar API (Phase 2):** ✅ VERIFIED
  - Account: `Thor Gmail` (`tingham@gmail.com`)
  - Persistent authorization token stored in `token.json`
- **Sync Engine & State Store (Phase 3):** ✅ COMPLETED & VERIFIED
  - **`pkg/models`**: Unified model with `Clone()` and deterministic SHA-256 content hashing.
  - **`pkg/rules`**:
    - **Birthday Filter:** All birthdays (Norwegian `bursdag`, `fødselsdag`, `\b\d+-års\b`, and English `birthday`) strictly excluded.
    - **Sync Window:** Starts **November 1, 2026** and spans **180 days forward** (through April 30, 2027).
    - **Historical Exclusion / Recurrence Normalization:** Any event ending before November 1, 2026 is ignored. Multi-year recurring events (`Guttene til TK`, `Guttene til LS`) have their series start aligned to November 2026 to prevent historical clutter.
    - **Custody Schedule Rule:** `Guttene til TK` / `Guttene til LS` synced as `transparent` (Available/Free) so CrossFit/PT booking availability is never blocked, and marked `is_immutable = true` in SQLite.
    - **CrossFit / PT Appointments:** Synced from Google to Apple `Hjemme` as busy timed blocks (`opaque`).
    - **Loop Prevention:** Bi-directional origin detection and SQLite mapping table.
  - **`pkg/storage`**: SQLite state store (`calsync.db`).
  - **`pkg/caldav`**: Full CalDAV client with redirect handling and RFC 5545 parser.
  - **`pkg/googlecal`**: Google Calendar API client with extended properties support.
  - **`cmd/calsync`**: CLI & Daemon compiled to [`bin/calsync.exe`](file:///C:/Users/nasroht/Documents/Projects%20GH/calendar-sync/bin/calsync.exe) with `--start-date 2026-11-01` and `--days 180` defaults.
  - **Unit tests**: 100% PASS across all packages.
  - **Dry-run verification**: 108 Apple events and 14 Google events scanned; all 18 birthdays safely skipped; custody schedules aligned to Nov 2026.

## Running the Sync
```powershell
# Live sync (November 2026 + 180 days forward, birthdays excluded)
.\bin\calsync.exe -sync

# Continuous background daemon
.\bin\calsync.exe -sync -daemon -interval 30m
```
