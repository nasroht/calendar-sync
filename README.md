# calendar-sync

Bidirectional, multi-calendar synchronization service between Apple iCloud (CalDAV) and Google Calendar with Git-style 3-way reconciliation, field-level privacy masking, and automated background execution.

## Key Features

- **Masterclass 3-Way Reconciliation:** Evaluates deltas against a SQLite baseline snapshot ($\Delta_A = A - S$ and $\Delta_G = G - S$), eliminating echo loops and ping-pong syncs.
- **Dentist Scenario Verified:** Changes made on iPhone propagate to Android; changes on Android propagate to iPhone.
- **Privacy Masking & Routing:** Events prefixed with `X ` or `x ` can be automatically routed to a private Apple Calendar (`Privat iCloud`) or masked as `Privat` on the shared family calendar (`Hjemme`).
- **Kid Custody Immunity:** Fixed custody schedules (`Guttene til TK` / `Guttene til LS`) are strictly immutable in Apple Calendar.
- **Zero-Flicker Background Automation:** Runs silently in the background on Windows Task Scheduler every 5 minutes with full logging in `calsync.log`.

## Quick Start

### Check Status & Logs
```powershell
Get-Content calsync.log -Tail 30
```

### Run Manually
```powershell
# Safe Dry-Run (preview what would change)
.\bin\calsync.exe -start-date today -days 180

# Live Sync
.\bin\calsync.exe -sync -start-date today -days 180
```

### Task Scheduler Management
```powershell
# Run sync right now
schtasks /Run /TN "CalendarSync"

# Pause / Resume
schtasks /Change /TN "CalendarSync" /Disable
schtasks /Change /TN "CalendarSync" /Enable
```
