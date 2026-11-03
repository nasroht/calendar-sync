package main

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Minimal .env loader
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
			// remove quotes if any
			v = strings.Trim(v, `"'`)
			if os.Getenv(k) == "" {
				os.Setenv(k, v)
			}
		}
	}
}

// CalDAV Client
type CalDAVClient struct {
	client   *http.Client
	baseURL  *url.URL
	username string
	password string
	verbose  bool
}

func NewCalDAVClient(rawURL, username, password string, verbose bool) (*CalDAVClient, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}

	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 {
				// Re-attach Authorization header if redirecting within apple/icloud
				if strings.HasSuffix(req.URL.Hostname(), "icloud.com") {
					req.Header.Set("Authorization", via[0].Header.Get("Authorization"))
				}
			}
			return nil
		},
	}

	return &CalDAVClient{
		client:   client,
		baseURL:  u,
		username: username,
		password: password,
		verbose:  verbose,
	}, nil
}

func (c *CalDAVClient) doRequest(method, endpoint string, depth string, body []byte) (*http.Response, error) {
	reqURL, err := c.baseURL.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint URL: %w", err)
	}

	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}

	req, err := http.NewRequest(method, reqURL.String(), bodyReader)
	if err != nil {
		return nil, err
	}

	req.SetBasicAuth(c.username, c.password)
	if depth != "" {
		req.Header.Set("Depth", depth)
	}
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	req.Header.Set("User-Agent", "calendar-sync/1.0 (miniwin)")

	if c.verbose {
		fmt.Printf("\n--> %s %s (Depth: %s)\n", method, reqURL.String(), depth)
		if len(body) > 0 {
			fmt.Printf("%s\n", string(body))
		}
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}

	// Update baseURL host if redirected
	if resp.Request != nil && resp.Request.URL != nil {
		c.baseURL.Scheme = resp.Request.URL.Scheme
		c.baseURL.Host = resp.Request.URL.Host
	}

	return resp, nil
}

// XML Data Structures for CalDAV Multi-Status
type Multistatus struct {
	XMLName   xml.Name   `xml:"multistatus"`
	Responses []Response `xml:"response"`
}

type Response struct {
	Href     string    `xml:"href"`
	Propstat []Propstat `xml:"propstat"`
}

type Propstat struct {
	Prop   Prop   `xml:"prop"`
	Status string `xml:"status"`
}

type Prop struct {
	CurrentUserPrincipal PrincipalWrapper `xml:"current-user-principal"`
	CalendarHomeSet      HrefWrapper      `xml:"calendar-home-set"`
	DisplayName          string           `xml:"displayname"`
	ResourceType         ResourceType     `xml:"resourcetype"`
	PrivilegeSet         PrivilegeSet     `xml:"current-user-privilege-set"`
	CalendarData         string           `xml:"calendar-data"`
}

type PrincipalWrapper struct {
	Href string `xml:"href"`
}

type HrefWrapper struct {
	Href string `xml:"href"`
}

type ResourceType struct {
	Collection *struct{} `xml:"collection"`
	Calendar   *struct{} `xml:"calendar"`
}

type PrivilegeSet struct {
	Privileges []Privilege `xml:"privilege"`
}

type Privilege struct {
	Read         *struct{} `xml:"read"`
	Write        *struct{} `xml:"write"`
	WriteContent *struct{} `xml:"write-content"`
	All          *struct{} `xml:"all"`
}

type CalendarInfo struct {
	DisplayName string
	Href        string
	CanRead     bool
	CanWrite    bool
}

func (c *CalDAVClient) DiscoverPrincipal() (string, error) {
	body := []byte(`<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:">
  <d:prop>
    <d:current-user-principal />
  </d:prop>
</d:propfind>`)

	resp, err := c.doRequest("PROPFIND", "/", "0", body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		respBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(respBytes))
	}

	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if c.verbose {
		fmt.Printf("<-- Response (%d bytes):\n%s\n", len(respData), string(respData))
	}

	var ms Multistatus
	if err := xml.Unmarshal(respData, &ms); err != nil {
		return "", fmt.Errorf("failed to parse XML: %w", err)
	}

	for _, r := range ms.Responses {
		for _, ps := range r.Propstat {
			if ps.Prop.CurrentUserPrincipal.Href != "" {
				return ps.Prop.CurrentUserPrincipal.Href, nil
			}
		}
	}

	return "", fmt.Errorf("current-user-principal not found in response")
}

func (c *CalDAVClient) DiscoverCalendarHome(principalHref string) (string, error) {
	body := []byte(`<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
  <d:prop>
    <c:calendar-home-set />
  </d:prop>
</d:propfind>`)

	resp, err := c.doRequest("PROPFIND", principalHref, "0", body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		respBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(respBytes))
	}

	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	var ms Multistatus
	if err := xml.Unmarshal(respData, &ms); err != nil {
		return "", fmt.Errorf("failed to parse XML: %w", err)
	}

	for _, r := range ms.Responses {
		for _, ps := range r.Propstat {
			if ps.Prop.CalendarHomeSet.Href != "" {
				return ps.Prop.CalendarHomeSet.Href, nil
			}
		}
	}

	return "", fmt.Errorf("calendar-home-set not found in response")
}

func (c *CalDAVClient) ListCalendars(calendarHomeHref string) ([]CalendarInfo, error) {
	body := []byte(`<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
  <d:prop>
    <d:displayname />
    <d:resourcetype />
    <d:current-user-privilege-set />
  </d:prop>
</d:propfind>`)

	resp, err := c.doRequest("PROPFIND", calendarHomeHref, "1", body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		respBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(respBytes))
	}

	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var ms Multistatus
	if err := xml.Unmarshal(respData, &ms); err != nil {
		return nil, fmt.Errorf("failed to parse XML: %w", err)
	}

	var list []CalendarInfo
	for _, r := range ms.Responses {
		for _, ps := range r.Propstat {
			if ps.Prop.ResourceType.Calendar != nil {
				canRead := false
				canWrite := false
				for _, priv := range ps.Prop.PrivilegeSet.Privileges {
					if priv.Read != nil || priv.All != nil {
						canRead = true
					}
					if priv.Write != nil || priv.WriteContent != nil || priv.All != nil {
						canWrite = true
					}
				}

				name := ps.Prop.DisplayName
				if name == "" {
					parts := strings.Split(strings.Trim(r.Href, "/"), "/")
					name = parts[len(parts)-1]
				}

				list = append(list, CalendarInfo{
					DisplayName: name,
					Href:        r.Href,
					CanRead:     canRead,
					CanWrite:    canWrite,
				})
			}
		}
	}

	return list, nil
}

func (c *CalDAVClient) FetchUpcomingEvents(calendarHref string, days int) error {
	now := time.Now().UTC()
	startStr := now.Format("20060102T150405Z")
	endStr := now.AddDate(0, 0, days).Format("20060102T150405Z")

	body := []byte(fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
  <d:prop>
    <d:getetag />
    <c:calendar-data />
  </d:prop>
  <c:filter>
    <c:comp-filter name="VCALENDAR">
      <c:comp-filter name="VEVENT">
        <c:time-range start="%s" end="%s"/>
      </c:comp-filter>
    </c:comp-filter>
  </c:filter>
</c:calendar-query>`, startStr, endStr))

	resp, err := c.doRequest("REPORT", calendarHref, "1", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		respBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("REPORT status %d: %s", resp.StatusCode, string(respBytes))
	}

	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	var ms Multistatus
	if err := xml.Unmarshal(respData, &ms); err != nil {
		return fmt.Errorf("failed to parse event XML: %w", err)
	}

	fmt.Printf("\n--- Events in next %d days (found %d items) ---\n", days, len(ms.Responses))
	count := 0
	for _, r := range ms.Responses {
		for _, ps := range r.Propstat {
			raw := ps.Prop.CalendarData
			if raw == "" {
				continue
			}
			count++
			summary := extractICSField(raw, "SUMMARY")
			dtstart := extractICSField(raw, "DTSTART")
			uid := extractICSField(raw, "UID")
			fmt.Printf("• [%s] %s (UID: %s)\n", dtstart, summary, uid)
		}
	}
	if count == 0 {
		fmt.Println("No upcoming events found in this window.")
	}

	return nil
}

func extractICSField(ics, field string) string {
	scanner := bufio.NewScanner(strings.NewReader(ics))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, field+":") || strings.HasPrefix(line, field+";") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				return parts[1]
			}
		}
	}
	return ""
}

func main() {
	loadEnv(".env")

	userFlag := flag.String("user", os.Getenv("ICLOUD_USERNAME"), "Apple ID email")
	passFlag := flag.String("pass", os.Getenv("ICLOUD_PASSWORD"), "Apple App-Specific Password")
	calFlag := flag.String("calendar", "Hjemme", "Target calendar name to inspect events")
	daysFlag := flag.Int("days", 14, "Days ahead to inspect events")
	verboseFlag := flag.Bool("v", false, "Verbose HTTP debug logs")
	flag.Parse()

	if *userFlag == "" || *passFlag == "" {
		fmt.Println("================================================================")
		fmt.Println("  calendar-sync : Phase 1 iCloud CalDAV Verification Tool")
		fmt.Println("================================================================")
		fmt.Println()
		fmt.Println("Missing credentials! Please provide via:")
		fmt.Println("  1. .env file (copy .env.example .env and fill in values), OR")
		fmt.Println("  2. CLI flags: -user <email> -pass <app-specific-password>")
		fmt.Println()
		fmt.Println("To create an Apple App-Specific Password:")
		fmt.Println("  1. Go to https://appleid.apple.com")
		fmt.Println("  2. Sign in -> 'Sign-In and Security' -> 'App-Specific Passwords'")
		fmt.Println("  3. Generate one (e.g. named 'calendar-sync')")
		fmt.Println()
		os.Exit(1)
	}

	fmt.Println("================================================================")
	fmt.Println("  calendar-sync : Phase 1 iCloud CalDAV Verification Tool")
	fmt.Println("================================================================")
	fmt.Printf("User: %s\n", *userFlag)
	fmt.Println("Connecting to https://caldav.icloud.com...")

	client, err := NewCalDAVClient("https://caldav.icloud.com", *userFlag, *passFlag, *verboseFlag)
	if err != nil {
		fmt.Printf("Error creating client: %v\n", err)
		os.Exit(1)
	}

	// 1. Discover principal
	fmt.Print("1. Discovering principal... ")
	principalHref, err := client.DiscoverPrincipal()
	if err != nil {
		fmt.Printf("FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("OK (%s)\n", principalHref)

	// 2. Discover calendar home
	fmt.Print("2. Discovering calendar home set... ")
	calHomeHref, err := client.DiscoverCalendarHome(principalHref)
	if err != nil {
		fmt.Printf("FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("OK (%s)\n", calHomeHref)

	// 3. List calendars
	fmt.Println("3. Listing calendars...")
	calendars, err := client.ListCalendars(calHomeHref)
	if err != nil {
		fmt.Printf("FAILED: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("\nFound %d calendars:\n", len(calendars))
	var targetCal *CalendarInfo
	for _, cal := range calendars {
		writeStatus := "Read-Only"
		if cal.CanWrite {
			writeStatus = "Read/Write"
		}
		star := "  "
		if strings.EqualFold(cal.DisplayName, *calFlag) {
			star = "★ "
			targetCal = &cal
		}
		fmt.Printf(" %s %-25s [%s]\n    Href: %s\n", star, cal.DisplayName, writeStatus, cal.Href)
	}

	// 4. Test Target Calendar events
	if targetCal != nil {
		fmt.Printf("\nTarget calendar '%s' found! (Write permission: %t)\n", targetCal.DisplayName, targetCal.CanWrite)
		fmt.Printf("Testing read access for next %d days...\n", *daysFlag)
		if err := client.FetchUpcomingEvents(targetCal.Href, *daysFlag); err != nil {
			fmt.Printf("Error fetching events: %v\n", err)
		} else {
			fmt.Println("\n>>> PHASE 1 SUCCESS: Apple iCloud CalDAV access verified! <<<")
		}
	} else {
		fmt.Printf("\nNotice: Calendar matching '%s' was not found in the list above.\n", *calFlag)
		fmt.Println("You can run with -calendar \"<Exact Calendar Name>\" to inspect a specific one.")
	}
}
