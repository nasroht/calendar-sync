# calendar-sync: Project Status & Implementation Plan

## Current State
- **Apple iCloud CalDAV (Phase 1):** ✅ VERIFIED
  - Target calendar: `Hjemme` (Href: `/1047470797/calendars/M2CD-1-1-9193264D-4D9E-4F09-B4AC-F8324036682F/`)
  - Target private calendar: `Privat iCloud` (Href: `/1047470797/calendars/C69A17B2-2017-4798-BFE4-580A942DE381/`)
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
    - **Field-Level Privacy Projection:** Events with `X ` or `x ` prefix are routed to `Privat iCloud` or masked as `Privat` on `Hjemme`. If rescheduled in Apple, Google's private title is protected and never erased.
    - **Kid Custody Invariant:** `Guttene til TK` / `Guttene til LS` remain strictly immutable in Apple Calendar. Any conflicting edits in Google are automatically reverted to match Apple.
    - **Reminders Normalization:** Proper `ForceSendFields` handling ensures Google Calendar API accepts updates without reminder conflicts.
  - **Unit Test Suite (12 Scenarios Passing 100%):**
    1. `TestOfflineBatchBurst_EndToEnd`: Multi-event chaos.
    2. `TestAntiZombie_RecreationWithSameTitle`: Recreating event with identical title after deletion.
    3. `TestConcurrentConflict_LastWriteWins`: Last-write-wins timestamp arbitration.
    4. `TestKidCustodyImmunity`: Custody schedule protection in Apple Calendar.
    5. `TestEventMoved_AppleToGoogle`: Dentist rescheduled on iPhone -> updates Android.
    6. `TestEventMoved_GoogleToApple`: CrossFit rescheduled on Android -> updates iPhone.
    7. `TestEventDeleted_AppleToGoogle_WithTombstone`: Deleted on Apple -> deleted on Google + tombstoned.
    8. `TestDeleteAndRecreateBeforeSync`: Event deleted and brand new created before sync.
    9. `TestRapidEditsBeforeSync_Collapsed`: Rapid offline edits collapsed into single sync.
    10. `TestPrivateMasked_AppleRescheduled_PreservesGoogleTitle`: Rescheduled private mask preserves Google title.
    11. `TestDatabaseLoss_SelfHealingRecovery`: Complete SQLite deletion self-healing recovery.
    12. `TestMultiSource_OptionARouting`: Multi-source calendar routing.
  - **Compiled Binary:** [`bin/calsync.exe`](file:///C:/Users/nasroht/Documents/Projects%20GH/calendar-sync/bin/calsync.exe).
- **Background Automation (Phase 4):** ✅ LIVE & OPERATIONAL
  - **Windows Scheduled Task:** `CalendarSync`
  - **Frequency:** Runs every 5 minutes, 24/7 (both on AC and battery power).
  - **Invisibility:** Runs through `run-sync.vbs` in `SW_HIDE` mode (zero console popups or window flash).
  - **Logging:** Appends full timestamped execution output to `calsync.log`.

---

## Operating Instructions

### Monitoring
```powershell
# View recent sync activity and status
Get-Content calsync.log -Tail 30

# Follow live sync output as it happens
Get-Content calsync.log -Wait -Tail 10
```

### Manual Controls
```powershell
# Trigger a synchronization run on demand immediately
schtasks /Run /TN "CalendarSync"

# Pause background sync
schtasks /Change /TN "CalendarSync" /Disable

# Resume background sync
schtasks /Change /TN "CalendarSync" /Enable

# Run manually in foreground (dry-run inspect mode)
.\bin\calsync.exe -start-date today -days 180

# Run manually in foreground (live sync)
.\bin\calsync.exe -sync -start-date today -days 180
```
