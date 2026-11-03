# calendar-sync

Bidirectional calendar synchronization service between Apple iCloud Calendar (CalDAV) and Google Calendar.

## Overview
- Synchronizes events between Apple iCloud (e.g. shared family calendar `Hjemme`) and Google Calendar (CrossFit / PT bookings).
- Maintains state in a local SQLite database to prevent infinite loops and duplicates.
- Designed to run as a lightweight background service on Windows (`miniwin`).

## Structure
- Phase 1: CalDAV Apple iCloud reader / validator
- Phase 2: Google Calendar API integration
- Phase 3: Sync engine & SQLite state store
- Phase 4: Windows background service runner
