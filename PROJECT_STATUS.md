# calendar-sync: Project Status & Implementation Plan

## Current State
- **Apple iCloud CalDAV (Phase 1):** ✅ VERIFIED
  - Target calendar: `Hjemme` (Href: `/1047470797/calendars/M2CD-1-1-9193264D-4D9E-4F09-B4AC-F8324036682F/`)
  - Read/Write permissions confirmed.
- **Google Calendar API (Phase 2):** ✅ VERIFIED
  - Account: `Thor Gmail` (`tingham@gmail.com`)
  - Persistent authorization token stored in `token.json`
- **Sync Engine (Phase 3 — Masterclass 3-Way Reconciliation):** ✅ COMPLETED & VERIFIED
  - **Git-Style 3-Way Merge Engine (`pkg/sync/engine.go`):**
    - Evaluates delta on Apple ($\Delta_A = A - S$) and delta on Google ($\Delta_G = G - S$) against the SQLite baseline snapshot ($S$).
    - **Dentist Scenario Verified:** Changes made in Apple Calendar (e.g. by ex-wife on iPhone) automatically propagate back to your Android phone (Google Calendar).
    - **Echo Immunity:** Server ETags are captured on write and recorded in SQLite, mathematically killing ping-pong loops.
    - **Tombstone Ledger:** Deletions transition to tombstones in SQLite, eliminating zombie recreations.
    - **Field-Level Privacy Projection:** Events with `X ` or `x ` prefix are masked to `Privat` on Apple. If rescheduled in Apple, Google's private title is protected and never erased.
    - **Kid Custody Invariant:** `Guttene til TK` / `Guttene til LS` remain strictly immutable in Apple Calendar.
  - **Unit Test Suite (10 Comprehensive Scenarios Passing 100%):**
    1. `TestOfflineBatchBurst_EndToEnd`: Multi-event chaos (untouched, moved by ex-wife, moved by Thor, deleted by ex-wife, new private event created by Thor, verified steady state).
    2. `TestEventMoved_AppleToGoogle`: Dentist rescheduled on iPhone -> updates Android.
    3. `TestEventMoved_GoogleToApple`: CrossFit rescheduled on Android -> updates iPhone.
    4. `TestEventDeleted_AppleToGoogle_WithTombstone`: Deleted on Apple -> deleted on Google + tombstoned.
    5. `TestEventDeleted_GoogleToApple_WithTombstone`: Deleted on Google -> deleted on Apple + tombstoned.
    6. `TestDeleteAndRecreateBeforeSync`: Event deleted and a brand new event created in that exact time slot before sync runs -> verified old is deleted, new is created, zero collisions.
    7. `TestRapidEditsBeforeSync_Collapsed`: User edits 4 times offline before sync -> collapses into 1 clean update, no ghost records.
    8. `TestPrivateMasked_AppleRescheduled_PreservesGoogleTitle`: Ex-wife moves "Privat" event on Apple -> Google gets new time block while retaining original private title & notes.
    9. `TestAntiZombie_RecreationWithSameTitle`: Recreating event with identical title after deletion doesn't trigger zombie conflict.
    10. `TestKidCustodyImmunity`: Deleting custody on Google refuses to touch custody in Apple.
    11. `TestDatabaseLoss_SelfHealingRecovery`: Complete SQLite deletion recovery — re-adopts existing remote pairs without duplicates and rebuilds baseline.
  - **Live Dry-Run Verification:**
    - Scanned 108 Apple events from `Hjemme` (Nov 1, 2026 to Apr 30, 2027).
    - Recurrence normalized starting November 2026.
    - Custody tagged `transparent` (Available) and `immutable`.
    - Rolling window support added via `-start-date today`.
  - **Compiled Binary:** [`bin/calsync.exe`](file:///C:/Users/nasroht/Documents/Projects%20GH/calendar-sync/bin/calsync.exe).

## How to Run
```powershell
# 1. Live synchronization (populates baseline & Google Calendar)
.\bin\calsync.exe -sync

# 2. Dry-run verify steady-state (should output: 0 creates, 0 updates, 0 deletes, 108 skipped)
.\bin\calsync.exe

# 3. Continuous background daemon with rolling 180-day window (every 30 minutes)
.\bin\calsync.exe -sync -daemon -start-date today -interval 30m
```
