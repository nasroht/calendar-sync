# calendar-sync

[![Go Version](https://img.shields.io/badge/Go-1.22+-00ADD8?style=flat&logo=go)](https://golang.org)
[![Sync Engine](https://img.shields.io/badge/Sync-3--Way%20Reconciliation-success)](pkg/sync)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20macOS-blue)](https://github.com/nasroht/calendar-sync)
[![Background Task](https://img.shields.io/badge/Task%20Scheduler-5%20min%20daemon-brightgreen)](#zero-flicker-background-automation)
[![Tests](https://img.shields.io/badge/Unit%20Tests-12%2F12%20Passing-brightgreen)](pkg/sync/engine_test.go)

A high-performance, bidirectional synchronization service bridging **Apple iCloud (CalDAV)** and **Google Calendar v3 API**. Engineered with Git-style 3-way reconciliation, multi-calendar consolidation, privacy-preserving routing, immutable family custody policies, and zero-flicker Windows background automation.

---

## Architecture & Core Features

```
                   +------------------------+
                   |     Apple iCloud       |
                   |  (p28-caldav.icloud)   |
                   +-----------+------------+
                               |
             +-----------------+-----------------+
             |                                   |
             v                                   v
    +-----------------+                 +------------------+
    |  Hjemme (Red)   |                 | Privat iCloud    |
    | (Family Shared) |                 |    (Green)       |
    +--------+--------+                 +--------+---------+
             |                                   |
             |       [ 3-Way Sync Engine ]       |
             +-----------------+-----------------+
                               |
                        [calsync.db]
                   (SQLite Baseline State)
                               |
                               v
                   +-----------------------+
                   |    Google Calendar    |
                   | (Thor Gmail / Primary)|
                   +-----------------------+
```

### 1. Masterclass 3-Way Reconciliation
* **Delta Evaluation:** Evaluates independent changes on Apple ($\Delta_A = A - S$) and Google ($\Delta_G = G - S$) against a baseline snapshot ($S$) stored in SQLite (`calsync.db`).
* **Echo Loop Termination:** Server ETags are captured on write and updated in SQLite, mathematically eliminating ping-pong feedback loops.
* **Dentist Scenario Verified:** Reschedules or edits made in Apple Calendar (e.g., family appointments on iPhone) propagate seamlessly to Android Google Calendar, and edits made in Android propagate to Apple.
* **Tombstone Ledger:** Deletions transition to tombstones in SQLite, permanently preventing deleted events from resurrecting as zombies.
* **Self-Healing Recovery:** If `calsync.db` is ever removed or corrupted, the engine re-adopts existing links through Google Calendar extended properties (`calsync_apple_uid`, `calsync_origin`, `calsync_apple_cal`) without creating duplicate events.

### 2. Multi-Source Topology & Option A Routing
* **Unified Google Calendar:** Consolidates both the **`Hjemme`** shared family calendar and **`Privat iCloud`** personal calendar into a single Google Calendar (`Thor Gmail` / `primary`).
* **Option A Routing:**
  * Events created in Google starting with `X ` or `x ` (e.g., `X Doctor Appointment`) are stripped of the prefix and pushed **unmasked** directly to **`Privat iCloud`**, completely invisible to family members on `Hjemme`.
  * Events created in Google without an `X ` prefix route to **`Hjemme`**.
  * Personal appointments created on Apple in `Privat iCloud` (PT, Meldekort, Nav, etc.) sync directly to Google unmasked.

### 3. Family Protection & Custody Invariants
* **Kid Custody Immunity:** Fixed custody schedules (`Guttene til TK` / `Guttene til LS`) are strictly immutable in Apple Calendar. The engine refuses to modify or delete them in Apple.
* **Transparency Projection:** Custody events are projected as `transparent` (Free) in Google Calendar so work availability remains open while family custody blocks remain clearly visible.
* **Privacy Field Masking:** When privacy masking is applied, event titles are safely masked on shared family surfaces while preserving private details in the source.
* **Reminders & Noise Filtering:** Apple Reminders (`VTODO`) and task lists are filtered out. Virtual Google Contact birthday entries and historical events prior to the rolling window cutoff are excluded.
* **Recurrence Normalization:** Historical recurrence start dates are normalized to the sync window boundary to eliminate phantom update loops.

---

## Project Structure

```
calendar-sync/
├── bin/
│   ├── calsync.exe         # Production synchronization binary
│   ├── caltest.exe         # Apple CalDAV discovery and verification utility
│   └── googletest.exe      # Google Calendar OAuth2 verification utility
├── cmd/
│   ├── calsync/main.go     # CLI entry point, scheduler daemon, and flag parser
│   ├── caltest/main.go     # CalDAV testing harness
│   └── googletest/main.go  # Google OAuth2 local listener & token refresher
├── pkg/
│   ├── caldav/             # CalDAV client, PROPFIND, REPORT, PUT, DELETE, ICS parser
│   ├── googlecal/          # Google Calendar v3 API client & extended properties
│   ├── models/             # Unified Event model and hashing logic
│   ├── rules/              # Business invariants, custody rules, privacy masking
│   ├── storage/            # SQLite store (calsync.db), mappings, tombstones, logs
│   └── sync/               # 3-way reconciliation engine & dry-run planner
├── run-sync.cmd            # Batch executor redirecting to calsync.log
├── run-sync.vbs            # Silent VBScript wrapper (SW_HIDE, zero console popup)
├── calsync.log             # Rotating execution logs
├── calsync.db              # SQLite sync baseline and mapping ledger
└── README.md
```

---

## Quick Start & Usage

### 1. Prerequisites
* **Go 1.22+**
* **Apple iCloud:** Apple ID with an App-Specific Password configured in `.env`:
  ```env
  ICLOUD_USERNAME=your-apple-id@icloud.com
  ICLOUD_PASSWORD=xxxx-xxxx-xxxx-xxxx
  ```
* **Google Cloud:** OAuth 2.0 Client Credentials saved as `credentials.json`. Generate `token.json` via:
  ```powershell
  go run ./cmd/googletest
  ```

### 2. Manual CLI Operations

```powershell
# Safe Dry-Run (preview planned changes without writing)
.\bin\calsync.exe -start-date today -days 180

# Execute Live Sync
.\bin\calsync.exe -sync -start-date today -days 180

# Verbose Dry-Run (includes skipped events)
.\bin\calsync.exe -v
```

#### CLI Flags Reference

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-sync` | `false` | Apply changes live (`false` performs safe read-only dry-run) |
| `-start-date` | `2026-11-01` | Start date (`YYYY-MM-DD` or `today`) |
| `-days` | `180` | Forward rolling window in days |
| `-apple-cal` | `Hjemme` | Primary Apple/iCloud shared family calendar name |
| `-private-cal` | `Privat iCloud`| Private Apple/iCloud calendar name |
| `-google-cal` | `primary` | Target Google Calendar ID |
| `-db` | `calsync.db` | Path to SQLite baseline database |
| `-v` | `false` | Verbose mode (displays skipped events and reasons) |

---

## Zero-Flicker Background Automation

A Windows Scheduled Task runs synchronization silently every 5 minutes without interrupting foreground work.

* **Silent Execution:** `run-sync.vbs` executes `run-sync.cmd` using `WScript.Shell.Run` with window style `0` (`SW_HIDE`), completely eliminating console window popups.
* **Persistent Logging:** Output is appended to `calsync.log` with execution timestamps.

### Operational Runbook

```powershell
# Tail recent sync logs
Get-Content calsync.log -Tail 30

# Follow live sync stream
Get-Content calsync.log -Wait -Tail 15

# Trigger an immediate synchronization run
schtasks /Run /TN "CalendarSync"

# Pause background sync
schtasks /Change /TN "CalendarSync" /Disable

# Resume background sync
schtasks /Change /TN "CalendarSync" /Enable

# Verify scheduled task status
schtasks /Query /TN "CalendarSync" /FO LIST /V
```

---

## Verification & Unit Test Suite

The engine is backed by a unit test suite covering 12 real-world concurrent scheduling and edge-case scenarios:

```powershell
go test -v ./...
```

| Test Case | Scenario Verified |
| :--- | :--- |
| `TestOfflineBatchBurst_EndToEnd` | Multi-event burst synchronization across offline periods |
| `TestAntiZombie_RecreationWithSameTitle` | Prevents deleted events from resurrecting when recreated with identical titles |
| `TestConcurrentConflict_LastWriteWins` | Resolves simultaneous edits in both calendars via deterministic timestamp arbitration |
| `TestKidCustodyImmunity` | Guarantees custody schedules cannot be altered or deleted in Apple Calendar |
| `TestEventMoved_AppleToGoogle` | Verifies rescheduling on Apple propagates to Google |
| `TestEventMoved_GoogleToApple` | Verifies rescheduling on Google propagates to Apple |
| `TestEventDeleted_AppleToGoogle_WithTombstone` | Verifies deletions transition to persistent tombstones |
| `TestDeleteAndRecreateBeforeSync` | Handles rapid deletion and recreation within an offline sync cycle |
| `TestRapidEditsBeforeSync_Collapsed` | Collapses successive edits made between sync cycles into a single update |
| `TestPrivateMasked_AppleRescheduled_PreservesGoogleTitle` | Protects private titles in Google when masked events are rescheduled in Apple |
| `TestDatabaseLoss_SelfHealingRecovery` | Recovers mapping state without duplicates following SQLite database loss |
| `TestMultiSource_OptionARouting` | Multi-calendar routing: `X ` prefix to `Privat iCloud`, non-prefixed to `Hjemme` |

---

## License

MIT License. Designed and maintained by Thor Ingham.
