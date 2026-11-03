package caldav

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"calendar-sync/pkg/models"
)

type CalendarInfo struct {
	DisplayName string
	Href        string
	CanRead     bool
	CanWrite    bool
}

type Client struct {
	httpClient *http.Client
	baseURL    *url.URL
	username   string
	password   string
	verbose    bool
}

func NewClient(rawURL, username, password string, verbose bool) (*Client, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}

	httpClient := &http.Client{
		Timeout: 45 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 {
				if strings.HasSuffix(req.URL.Hostname(), "icloud.com") {
					req.Header.Set("Authorization", via[0].Header.Get("Authorization"))
				}
			}
			return nil
		},
	}

	return &Client{
		httpClient: httpClient,
		baseURL:    u,
		username:   username,
		password:   password,
		verbose:    verbose,
	}, nil
}

func (c *Client) doRequest(method, endpoint, depth string, body []byte, extraHeaders map[string]string) (*http.Response, error) {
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
	req.Header.Set("User-Agent", "calendar-sync/1.0 (miniwin)")

	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	if c.verbose {
		fmt.Printf("--> %s %s (Depth: %s)\n", method, reqURL.String(), depth)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.Request != nil && resp.Request.URL != nil {
		c.baseURL.Scheme = resp.Request.URL.Scheme
		c.baseURL.Host = resp.Request.URL.Host
	}

	return resp, nil
}

type Multistatus struct {
	XMLName   xml.Name   `xml:"multistatus"`
	Responses []Response `xml:"response"`
}

type Response struct {
	Href     string     `xml:"href"`
	Propstat []Propstat `xml:"propstat"`
}

type Propstat struct {
	Prop   Prop   `xml:"prop"`
	Status string `xml:"status"`
}

type Prop struct {
	CurrentUserPrincipal struct {
		Href string `xml:"href"`
	} `xml:"current-user-principal"`
	CalendarHomeSet struct {
		Href string `xml:"href"`
	} `xml:"calendar-home-set"`
	DisplayName  string `xml:"displayname"`
	ResourceType struct {
		Collection *struct{} `xml:"collection"`
		Calendar   *struct{} `xml:"calendar"`
	} `xml:"resourcetype"`
	PrivilegeSet struct {
		Privileges []struct {
			Read         *struct{} `xml:"read"`
			Write        *struct{} `xml:"write"`
			WriteContent *struct{} `xml:"write-content"`
			All          *struct{} `xml:"all"`
		} `xml:"privilege"`
	} `xml:"current-user-privilege-set"`
	GetETag      string `xml:"getetag"`
	CalendarData string `xml:"calendar-data"`
}

func (c *Client) DiscoverPrincipal() (string, error) {
	body := []byte(`<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:">
  <d:prop>
    <d:current-user-principal />
  </d:prop>
</d:propfind>`)

	resp, err := c.doRequest("PROPFIND", "/", "0", body, map[string]string{
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		return "", fmt.Errorf("principal discovery returned HTTP %d", resp.StatusCode)
	}

	var ms Multistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return "", err
	}

	for _, r := range ms.Responses {
		for _, ps := range r.Propstat {
			if ps.Prop.CurrentUserPrincipal.Href != "" {
				return ps.Prop.CurrentUserPrincipal.Href, nil
			}
		}
	}
	return "", fmt.Errorf("current-user-principal href not found")
}

func (c *Client) DiscoverCalendarHome(principalHref string) (string, error) {
	body := []byte(`<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
  <d:prop>
    <c:calendar-home-set />
  </d:prop>
</d:propfind>`)

	resp, err := c.doRequest("PROPFIND", principalHref, "0", body, map[string]string{
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		return "", fmt.Errorf("calendar-home-set discovery returned HTTP %d", resp.StatusCode)
	}

	var ms Multistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return "", err
	}

	for _, r := range ms.Responses {
		for _, ps := range r.Propstat {
			if ps.Prop.CalendarHomeSet.Href != "" {
				return ps.Prop.CalendarHomeSet.Href, nil
			}
		}
	}
	return "", fmt.Errorf("calendar-home-set href not found")
}

func (c *Client) FindCalendar(calendarHomeHref, targetName string) (*CalendarInfo, error) {
	body := []byte(`<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
  <d:prop>
    <d:displayname />
    <d:resourcetype />
    <d:current-user-privilege-set />
  </d:prop>
</d:propfind>`)

	resp, err := c.doRequest("PROPFIND", calendarHomeHref, "1", body, map[string]string{
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		return nil, fmt.Errorf("list calendars returned HTTP %d", resp.StatusCode)
	}

	var ms Multistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return nil, err
	}

	for _, r := range ms.Responses {
		for _, ps := range r.Propstat {
			if ps.Prop.ResourceType.Calendar != nil {
				name := strings.TrimSpace(ps.Prop.DisplayName)
				if strings.EqualFold(name, targetName) {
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
					return &CalendarInfo{
						DisplayName: name,
						Href:        r.Href,
						CanRead:     canRead,
						CanWrite:    canWrite,
					}, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("calendar '%s' not found", targetName)
}

// FetchEvents executes a CalDAV calendar-query REPORT for events overlapping [start, end]
func (c *Client) FetchEvents(calendarHref string, start, end time.Time) ([]*models.Event, error) {
	startStr := start.UTC().Format("20060102T150405Z")
	endStr := end.UTC().Format("20060102T150405Z")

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

	resp, err := c.doRequest("REPORT", calendarHref, "1", body, map[string]string{
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 207 && resp.StatusCode != 200 {
		respBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("REPORT returned HTTP %d: %s", resp.StatusCode, string(respBytes))
	}

	var ms Multistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return nil, fmt.Errorf("failed to parse REPORT XML: %w", err)
	}

	var events []*models.Event
	for _, r := range ms.Responses {
		for _, ps := range r.Propstat {
			rawICS := ps.Prop.CalendarData
			if rawICS == "" {
				continue
			}

			ev, err := ParseICSEvent(rawICS)
			if err != nil {
				continue
			}

			ev.AppleHref = r.Href
			ev.AppleETag = strings.Trim(ps.Prop.GetETag, `"`)
			ev.ETag = ev.AppleETag
			events = append(events, ev)
		}
	}

	return events, nil
}

// PutEvent uploads a new or modified event to the calendar collection via HTTP PUT
// Returns the new ETag and error
func (c *Client) PutEvent(calendarHref string, ev *models.Event) (string, error) {
	icsData := GenerateICS(ev)
	if !strings.HasSuffix(calendarHref, "/") {
		calendarHref += "/"
	}
	eventEndpoint := fmt.Sprintf("%s%s.ics", calendarHref, ev.UID)

	headers := map[string]string{
		"Content-Type": "text/calendar; charset=utf-8",
	}

	resp, err := c.doRequest("PUT", eventEndpoint, "", []byte(icsData), headers)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 201 && resp.StatusCode != 204 && resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("PUT event returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	newETag := strings.Trim(resp.Header.Get("ETag"), `"`)
	return newETag, nil
}

// DeleteEvent deletes an event from Apple CalDAV
func (c *Client) DeleteEvent(eventHref string, etag string) error {
	headers := make(map[string]string)
	if etag != "" {
		headers["If-Match"] = fmt.Sprintf(`"%s"`, etag)
	}

	resp, err := c.doRequest("DELETE", eventHref, "", nil, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 204 && resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("DELETE returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	return nil
}
