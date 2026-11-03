package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/calendar/v3"
	"google.golang.org/api/option"
)

const tokenFile = "token.json"
const credentialsFile = "credentials.json"

func main() {
	fmt.Println("================================================================")
	fmt.Println("  calendar-sync : Phase 2 Google Calendar Verification Tool")
	fmt.Println("================================================================")

	ctx := context.Background()

	credBytes, err := os.ReadFile(credentialsFile)
	if err != nil {
		log.Fatalf("Unable to read client secret file %s: %v\nMake sure credentials.json is in the project directory.", credentialsFile, err)
	}

	// We request full calendar access to read and create/sync events
	config, err := google.ConfigFromJSON(credBytes, calendar.CalendarScope)
	if err != nil {
		log.Fatalf("Unable to parse client secret file to config: %v", err)
	}

	client := getClient(ctx, config)

	srv, err := calendar.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		log.Fatalf("Unable to retrieve Calendar client: %v", err)
	}

	fmt.Println("\n1. Fetching your Google Calendars...")
	calList, err := srv.CalendarList.List().Do()
	if err != nil {
		log.Fatalf("Unable to retrieve calendar list: %v", err)
	}

	if len(calList.Items) == 0 {
		fmt.Println("No calendars found.")
		return
	}

	var primaryID string
	for _, item := range calList.Items {
		star := "  "
		if item.Primary {
			star = "★ "
			primaryID = item.Id
		}
		role := item.AccessRole
		fmt.Printf(" %s %-30s (ID: %s) [%s]\n", star, item.Summary, item.Id, role)
	}

	if primaryID == "" {
		primaryID = "primary"
	}

	days := 14
	fmt.Printf("\n2. Querying upcoming events from primary calendar (next %d days)...\n", days)
	tMin := time.Now().UTC().Format(time.RFC3339)
	tMax := time.Now().UTC().AddDate(0, 0, days).Format(time.RFC3339)

	events, err := srv.Events.List(primaryID).
		ShowDeleted(false).
		SingleEvents(true).
		TimeMin(tMin).
		TimeMax(tMax).
		OrderBy("startTime").
		Do()
	if err != nil {
		log.Fatalf("Unable to retrieve upcoming events: %v", err)
	}

	if len(events.Items) == 0 {
		fmt.Println("No upcoming events found.")
	} else {
		fmt.Printf("Found %d upcoming events:\n", len(events.Items))
		for _, item := range events.Items {
			date := item.Start.DateTime
			if date == "" {
				date = item.Start.Date // all-day event
			}
			fmt.Printf("• [%s] %s (ID: %s)\n", date, item.Summary, item.Id)
		}
	}

	fmt.Println("\n>>> PHASE 2 SUCCESS: Google Calendar API access verified! <<<")
	fmt.Println("Persistent token saved to token.json. Future syncs will run automatically.")
}

func getClient(ctx context.Context, config *oauth2.Config) *http.Client {
	tok, err := tokenFromFile(tokenFile)
	if err != nil {
		tok = getTokenFromWeb(config)
		saveToken(tokenFile, tok)
	}
	return config.Client(ctx, tok)
}

func getTokenFromWeb(config *oauth2.Config) *oauth2.Token {
	// Start local listener on an available port
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("Unable to start local HTTP listener: %v", err)
	}
	defer listener.Close()

	port := listener.Addr().(*net.TCPAddr).Port
	redirectURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	config.RedirectURL = redirectURL

	authURL := config.AuthCodeURL("state-token", oauth2.AccessTypeOffline, oauth2.ApprovalForce)

	codeChan := make(chan string)
	errChan := make(chan error)

	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code := r.URL.Query().Get("code")
			if code == "" {
				errMsg := r.URL.Query().Get("error")
				http.Error(w, "Authentication failed: "+errMsg, http.StatusBadRequest)
				errChan <- fmt.Errorf("auth error: %s", errMsg)
				return
			}

			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<html><body style="font-family:sans-serif;text-align:center;padding:50px;">
				<h2 style="color:#10b981;">Authentication Successful!</h2>
				<p>You can close this tab and return to your terminal.</p>
			</body></html>`)

			codeChan <- code
		}),
	}

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			errChan <- err
		}
	}()

	fmt.Println("\nOpening browser for Google Authorization...")
	fmt.Printf("If the browser doesn't open automatically, visit this URL:\n\n%s\n\n", authURL)

	openBrowser(authURL)

	select {
	case code := <-codeChan:
		_ = server.Shutdown(context.Background())
		tok, err := config.Exchange(context.Background(), code)
		if err != nil {
			log.Fatalf("Unable to exchange code for token: %v", err)
		}
		return tok
	case err := <-errChan:
		_ = server.Shutdown(context.Background())
		log.Fatalf("OAuth flow failed: %v", err)
		return nil
	case <-time.After(3 * time.Minute):
		_ = server.Shutdown(context.Background())
		log.Fatalf("Timed out waiting for browser authorization.")
		return nil
	}
}

func tokenFromFile(file string) (*oauth2.Token, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tok := &oauth2.Token{}
	err = json.NewDecoder(f).Decode(tok)
	return tok, err
}

func saveToken(path string, token *oauth2.Token) {
	fmt.Printf("Saving credential token to: %s\n", path)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		log.Fatalf("Unable to cache oauth token: %v", err)
	}
	defer f.Close()
	json.NewEncoder(f).Encode(token)
}

func openBrowser(url string) {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "windows":
		cmd = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		cmd = "open"
		args = []string{url}
	default:
		cmd = "xdg-open"
		args = []string{url}
	}
	_ = exec.Command(cmd, args...).Start()
}
