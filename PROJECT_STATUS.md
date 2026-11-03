# calendar-sync: Project Status & Implementation Plan

## Current State
- **Apple iCloud CalDAV (Phase 1):** ✅ VERIFIED
  - Successfully connected to `https://caldav.icloud.com`
  - Target calendar: `Hjemme` (Href: `/1047470797/calendars/M2CD-1-1-9193264D-4D9E-4F09-B4AC-F8324036682F/`)
  - Read/Write permissions confirmed; family events visible.
- **Google Calendar API (Phase 2):** ✅ VERIFIED
  - Account: `Thor Gmail` (`tingham@gmail.com`)
  - OAuth 2.0 client configured with `credentials.json`
  - Persistent authorization token stored in `token.json`
- **Sync Engine & State Store (Phase 3):** ✅ COMPLETED & VERIFIED (DRY-RUN)
  - **`pkg/models`**: Unified calendar model with deterministic SHA-256 content hashing.
  - **`pkg/rules`**: Locked business rules:
    - Custody schedule detection (`Guttene til TK` / `Guttene til LS`): strictly immutable in Apple, synced as `transparent` (Available/Free) to Google.
    - CrossFit/PT booking detection: synced as `opaque` (Busy) blocks to Apple `Hjemme`.
    - Bidirectional loop prevention via origin tagging and SQLite mapping table.
  - **`pkg/storage`**: SQLite state store (`calsync.db`) powered by pure-Go driver (`modernc.org/sqlite`).
  - **`pkg/caldav`**: Full CalDAV client with redirect handling and RFC 5545 iCalendar parser/generator.
  - **`pkg/googlecal`**: Google Calendar API client with extended properties support.
  - **`pkg/sync`**: Diff planner, hash comparator, and transaction coordinator.
  - **`cmd/calsync`**: CLI & Daemon compiled to [`bin/calsync.exe`](file:///C:/Users/nasroht/Documents/Projects%20GH/calendar-sync/bin/calsync.exe).
  - **Unit tests**: 100% pass across all packages (`pkg/rules`, `pkg/caldav`, `pkg/storage`).
  - **Dry-run verified**: Successfully scanned 16 Apple events; custody schedules properly tagged as immutable & transparent; live writes held safely until explicit confirmation.

## Locked Rules Enforced
1. **Kid Custody Schedules ("Guttene til TK" / "Guttene til LS"):**
   - **iCloud:** Strictly read-only / immutable (`is_immutable = true`). Never modified or deleted in Apple Calendar.
   - **Google:** Synced as all-day events with `transparency: "transparent"` (Show as: Available/Free) so CrossFit/PT booking availability is not blocked.
2. **CrossFit / PT Appointments:**
   - Synced from Google to Apple `Hjemme` as busy timed blocks.
3. **Loop Prevention:**
   - SQLite state store (`calsync.db`) tracking UID mappings and SHA-256 content hashes.
   - Google private extended properties (`calsync_apple_uid`) as secondary safeguard.
   - Apple `X-CALSYNC-ORIGIN: google` for reverse loop prevention.

## Next Step: Phase 4
- Run initial live synchronization:
  ```powershell
  .\bin\calsync.exe -sync
  ```
- Run continuously in daemon mode:
  ```powershell
  .\bin\calsync.exe -sync -daemon -interval 30m
  ```
- Configure Windows Service or Task Scheduler for automatic background operation on `miniwin`.
