# calendar-sync: Project Status & Implementation Plan

## Current State
- **Apple iCloud CalDAV (Phase 1):** ✅ VERIFIED
  - Target calendar: `Hjemme` (Href: `/1047470797/calendars/M2CD-1-1-9193264D-4D9E-4F09-B4AC-F8324036682F/`)
  - Read/Write permissions confirmed.
- **Google Calendar API (Phase 2):** ✅ VERIFIED
  - Account: `Thor Gmail` (`tingham@gmail.com`)
  - Persistent authorization token stored in `token.json`
- **Sync Engine & State Store (Phase 3):** ✅ COMPLETED & VERIFIED
  - **Full Bidirectional Sync (Option A):**
    - All Apple `Hjemme` events (commitments, sports, family events like *Tante Marta 80-års lag*, etc.) sync to Google Calendar.
    - All user appointments in Google Calendar sync to Apple `Hjemme`.
    - Google Contacts virtual vCard birthdays (`eventType == "birthday"`) are automatically excluded from syncing to Apple.
  - **Privacy Masking ("X " / "x " prefix):**
    - Any Google Calendar event beginning with `X ` or `x ` is automatically masked when synced to the Apple family calendar:
      - Title is masked to **`Privat`**
      - Description and location are wiped clean
      - Time block is preserved as **`opaque` (Busy)** so the family knows you are unavailable.
  - **Kid Custody Schedules (`Guttene til TK` / `Guttene til LS`):**
    - Strictly immutable in Apple (`is_immutable = true`).
    - Synced to Google as `transparent` (Available/Free) so scheduling tools never block booking availability.
  - **Window Normalization:**
    - Default window: From **November 1, 2026** forward **180 days** (through April 30, 2027).
    - Recurring series (`Guttene til TK`, `Guttene til LS`) have their series start aligned to November 2026 to prevent historical clutter from 2024/2025.
  - **Unit Tests:** 100% PASS across all packages.
  - **Dry-Run Verified:** Clean diff planned without side effects.

## Running the Sync
```powershell
# Live sync
.\bin\calsync.exe -sync

# Continuous background daemon (every 30 minutes)
.\bin\calsync.exe -sync -daemon -interval 30m
```
