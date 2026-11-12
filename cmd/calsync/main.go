package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"calendar-sync/pkg/caldav"
	"calendar-sync/pkg/googlecal"
	"calendar-sync/pkg/storage"
	syncpkg "calendar-sync/pkg/sync"
)

func loadEnv(path string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			k := strings.TrimSpace(parts[0])
			v := strings.TrimSpace(parts[1])
			v = strings.Trim(v, `"'`)
			if os.Getenv(k) == "" {
				os.Setenv(k, v)
			}
		}
	}
}

func main() {
	loadEnv(".env")

	dryRunFlag := flag.Bool("dry-run", true, "Perform dry-run without writing changes (default: true)")
	syncFlag := flag.Bool("sync", false, "Actually apply synchronization changes (overrides dry-run)")
	startDateFlag := flag.String("start-date", "2026-11-01", "Start date for sync window (YYYY-MM-DD)")
	daysFlag := flag.Int("days", 180, "Sync window ahead in days (default: 180)")
	dbFlag := flag.String("db", "calsync.db", "Path to SQLite database file")
	appleCalFlag := flag.String("apple-cal", "Hjemme", "Target Apple iCloud family calendar name")
	privateCalFlag := flag.String("private-cal", "Privat iCloud", "Target Apple iCloud private personal calendar name (optional)")
	googleCalFlag := flag.String("google-cal", "primary", "Target Google calendar ID")
	credFileFlag := flag.String("credentials", "credentials.json", "Google OAuth credentials.json path")
	tokenFileFlag := flag.String("token", "token.json", "Google OAuth token.json path")
	daemonFlag := flag.Bool("daemon", false, "Run continuously as a background service")
	intervalFlag := flag.Duration("interval", 30*time.Minute, "Sync interval when running in daemon mode")
	verboseFlag := flag.Bool("v", false, "Verbose output (show skipped events)")
	flag.Parse()

	isDryRun := *dryRunFlag
	if *syncFlag {
		isDryRun = false
	}

	modeStr := "DRY-RUN (Safe / Read-Only)"
	if !isDryRun {
		modeStr = "LIVE SYNC (Writing changes)"
	}

	fmt.Println("================================================================")
	fmt.Printf("  calendar-sync : Phase 3 Sync Engine [%s] - %s\n", modeStr, time.Now().Format("2006-01-02 15:04:05"))
	fmt.Println("================================================================")

	icloudUser := os.Getenv("ICLOUD_USERNAME")
	icloudPass := os.Getenv("ICLOUD_PASSWORD")
	if icloudUser == "" || icloudPass == "" {
		log.Fatalf("Error: ICLOUD_USERNAME and ICLOUD_PASSWORD must be configured in .env")
	}

	if _, err := os.Stat(*credFileFlag); err != nil {
		log.Fatalf("Error: Google credentials file %s not found", *credFileFlag)
	}
	if _, err := os.Stat(*tokenFileFlag); err != nil {
		log.Fatalf("Error: Google token file %s not found. Please run googletest first.", *tokenFileFlag)
	}

	loc, err := time.LoadLocation("Europe/Oslo")
	if err != nil {
		loc = time.Local
	}

	// Initialize SQLite Store
	dbAbsPath, _ := filepath.Abs(*dbFlag)
	store, err := storage.NewStore(dbAbsPath)
	if err != nil {
		log.Fatalf("Failed to initialize database store: %v", err)
	}
	defer store.Close()

	// Initialize Apple CalDAV Client
	appleClient, err := caldav.NewClient("https://caldav.icloud.com", icloudUser, icloudPass, *verboseFlag)
	if err != nil {
		log.Fatalf("Failed to initialize Apple CalDAV client: %v", err)
	}

	// Discover Apple Principal & Calendar
	fmt.Print("Connecting to Apple CalDAV... ")
	principalHref, err := appleClient.DiscoverPrincipal()
	if err != nil {
		log.Fatalf("Failed to discover Apple principal: %v", err)
	}

	homeHref, err := appleClient.DiscoverCalendarHome(principalHref)
	if err != nil {
		log.Fatalf("Failed to discover Apple calendar home: %v", err)
	}

	appleCal, err := appleClient.FindCalendar(homeHref, *appleCalFlag)
	if err != nil {
		log.Fatalf("Failed to locate Apple calendar '%s': %v", *appleCalFlag, err)
	}
	fmt.Printf("OK (Found '%s' at %s)\n", appleCal.DisplayName, appleCal.Href)

	// Initialize Google Calendar Client
	ctx := context.Background()
	fmt.Print("Connecting to Google Calendar API... ")
	googleClient, err := googlecal.NewClient(ctx, *credFileFlag, *tokenFileFlag)
	if err != nil {
		log.Fatalf("Failed to initialize Google Calendar client: %v", err)
	}
	fmt.Println("OK")

	engine := syncpkg.NewEngine(appleClient, googleClient, store, appleCal.Href, *googleCalFlag)

	if *privateCalFlag != "" {
		privateCal, err := appleClient.FindCalendar(homeHref, *privateCalFlag)
		if err == nil && privateCal != nil {
			fmt.Printf("Connected Private Apple Calendar: '%s' (Href: %s)\n", privateCal.DisplayName, privateCal.Href)
			engine.WithPrivateCalendar(privateCal.Href)
		} else {
			fmt.Printf("Note: Private Apple Calendar '%s' not found (running in single-source mode)\n", *privateCalFlag)
		}
	}

	runSync := func() {
		var start time.Time
		if strings.EqualFold(*startDateFlag, "today") {
			now := time.Now().In(loc)
			start = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		} else {
			var err error
			start, err = time.ParseInLocation("2006-01-02", *startDateFlag, loc)
			if err != nil {
				log.Fatalf("Invalid start date '%s': %v", *startDateFlag, err)
			}
		}
		end := start.AddDate(0, 0, *daysFlag)

		fmt.Printf("\n--- Planning sync: From %s forward %d days (%s to %s) ---\n",
			start.Format("2006-01-02"), *daysFlag, start.Format("2006-01-02"), end.Format("2006-01-02"))
		fmt.Println("Policy: Birthdays excluded. Historical events prior to November 2026 excluded.")

		plan, err := engine.Plan(ctx, start, end, loc)
		if err != nil {
			log.Printf("Sync planning error: %v", err)
			return
		}

		fmt.Printf("Scanned %d Apple event(s) and %d Google event(s).\n\n",
			plan.AppleEventCount, plan.GoogleEventCount)

		creates := 0
		updates := 0
		deletes := 0
		skips := 0

		for _, act := range plan.Actions {
			switch act.Type {
			case syncpkg.ActionCreateInGoogle:
				creates++
				tagStr := ""
				if act.IsImmutable {
					tagStr = " [IMMUTABLE CUSTODY]"
				} else if act.IsPrivate {
					tagStr = " [PRIVATE MASKED]"
				}
				fmt.Printf(" [+] CREATE in Google: '%s'%s\n", act.Event.Summary, tagStr)
				fmt.Printf("     When: %s | Transparency: %s\n", act.Event.DisplayTime(), act.Event.Transparency)
				fmt.Printf("     Reason: %s\n\n", act.Reason)

			case syncpkg.ActionUpdateInGoogle:
				updates++
				tagStr := ""
				if act.IsPrivate {
					tagStr = " [PRIVATE MASKED]"
				}
				fmt.Printf(" [~] UPDATE in Google: '%s'%s (ID: %s)\n", act.Event.Summary, tagStr, act.TargetID)
				fmt.Printf("     When: %s | Transparency: %s\n", act.Event.DisplayTime(), act.Event.Transparency)
				fmt.Printf("     Reason: %s\n\n", act.Reason)

			case syncpkg.ActionCreateInApple:
				creates++
				privStr := ""
				if act.IsPrivate {
					privStr = " [PRIVATE MASKED]"
				}
				fmt.Printf(" [+] CREATE in Apple (%s): '%s'%s\n", appleCal.DisplayName, act.Event.Summary, privStr)
				fmt.Printf("     When: %s | Transparency: %s\n", act.Event.DisplayTime(), act.Event.Transparency)
				fmt.Printf("     Reason: %s\n\n", act.Reason)

			case syncpkg.ActionUpdateInApple:
				updates++
				privStr := ""
				if act.IsPrivate {
					privStr = " [PRIVATE MASKED]"
				}
				fmt.Printf(" [~] UPDATE in Apple (%s): '%s'%s\n", appleCal.DisplayName, act.Event.Summary, privStr)
				fmt.Printf("     When: %s\n", act.Event.DisplayTime())
				fmt.Printf("     Reason: %s\n\n", act.Reason)

			case syncpkg.ActionDeleteInGoogle:
				deletes++
				fmt.Printf(" [-] DELETE in Google: '%s' (ID: %s)\n", act.Event.Summary, act.TargetID)
				fmt.Printf("     Reason: %s\n\n", act.Reason)

			case syncpkg.ActionDeleteInApple:
				deletes++
				fmt.Printf(" [-] DELETE in Apple: '%s'\n", act.Event.Summary)
				fmt.Printf("     Reason: %s\n\n", act.Reason)

			case syncpkg.ActionSkip:
				skips++
				if *verboseFlag {
					fmt.Printf(" [=] SKIP: '%s' (%s)\n", act.Event.Summary, act.Reason)
				}
			}
		}

		fmt.Printf("Summary: %d to create, %d to update, %d to delete, %d skipped\n",
			creates, updates, deletes, skips)

		if isDryRun {
			fmt.Println("\n>>> DRY RUN COMPLETE: No changes written. <<<")
			fmt.Println("To apply these changes, run with: .\\bin\\calsync.exe -sync")
		} else {
			if creates+updates+deletes == 0 {
				if err := engine.Execute(ctx, plan, false); err != nil {
					log.Printf("Sync state update error: %v", err)
				}
				fmt.Println("\nCalendars are already fully in sync! No actions needed.")
				return
			}
			fmt.Println("\nApplying synchronization changes...")
			if err := engine.Execute(ctx, plan, false); err != nil {
				log.Printf("Sync execution error: %v", err)
			} else {
				fmt.Println(">>> SYNC SUCCESSFUL! All changes written and recorded to state store. <<<")
			}
		}
	}

	runSync()

	if *daemonFlag {
		fmt.Printf("\nDaemon mode active. Running every %v. Press Ctrl+C to stop.\n", *intervalFlag)
		ticker := time.NewTicker(*intervalFlag)
		defer ticker.Stop()

		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

		for {
			select {
			case <-ticker.C:
				runSync()
			case <-sigChan:
				fmt.Println("\nStopping daemon...")
				return
			}
		}
	}
}
