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
  - **Unit Tests:** 100% PASS across all packages, including automated simulations for `TestDentistScenario` and `TestPrivateMaskingProtection`.
  - **Compiled Binary:** [`bin/calsync.exe`](file:///C:/Users/nasroht/Documents/Projects%20GH/calendar-sync/bin/calsync.exe).

## How to Run
```powershell
# 1. Live synchronization (populates baseline & Google Calendar)
.\bin\calsync.exe -sync

# 2. Continuous background daemon (every 30 minutes)
.\bin\calsync.exe -sync -daemon -interval 30m
```
