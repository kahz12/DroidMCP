package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
)

// maxResponseBytes caps a single CalDAV response. A calendar-query over a year
// of a busy calendar stays far below it; past it the server is misbehaving and
// decoding the rest would only grow the heap.
const maxResponseBytes = 32 << 20

// calendarCacheTTL is how long the discovered calendar list is reused before
// the next tool call discovers it again. Discovery costs three PROPFINDs, and
// calendars are rarely added or removed.
const calendarCacheTTL = 5 * time.Minute

var (
	errResponseTooLarge = fmt.Errorf("CalDAV response larger than %d bytes", maxResponseBytes)
	errNoCalendars      = errors.New("the CalDAV account has no calendar that holds events")
)

// serviceConfig is what main reads from the environment.
type serviceConfig struct {
	URL             string
	Username        string
	Password        string
	DefaultCalendar string
	Location        *time.Location
}

// service is the server's connection to one CalDAV account.
type service struct {
	client          *caldav.Client
	endpoint        *url.URL
	loc             *time.Location
	defaultCalendar string
	now             func() time.Time

	mu      sync.Mutex
	cached  []caldav.Calendar
	fetched time.Time
}

// newService checks the configuration and builds the client. Nothing is sent
// to the server yet.
func newService(c serviceConfig) (*service, error) {
	endpoint, err := parseEndpoint(c.URL)
	if err != nil {
		return nil, err
	}
	if (c.Username == "") != (c.Password == "") {
		return nil, fmt.Errorf("%s and %s must be set together", envUsername, envPassword)
	}
	if endpoint.Scheme == "http" && !isLocalHost(endpoint.Hostname()) {
		return nil, fmt.Errorf("%s must use https for a server outside the local network: plain http would send the account's password in the clear", envURL)
	}
	hc := &davHTTPClient{
		client:   newHTTPClient(endpoint),
		username: c.Username,
		password: c.Password,
	}
	client, err := caldav.NewClient(hc, endpoint.String())
	if err != nil {
		return nil, err
	}
	loc := c.Location
	if loc == nil {
		loc = time.Local
	}
	return &service{
		client:          client,
		endpoint:        endpoint,
		loc:             loc,
		defaultCalendar: strings.TrimSpace(c.DefaultCalendar),
		now:             time.Now,
	}, nil
}

// parseEndpoint validates DROIDMCP_CALDAV_URL. Credentials go in their own
// variables, never in the URL, so the URL is safe to log.
func parseEndpoint(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%s is not set: give the CalDAV address of the account (see docs/usage.md for Nextcloud, iCloud, Fastmail and Radicale)", envURL)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", envURL, err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("%s must be an http or https URL, got %q", envURL, raw)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("%s has no host: %q", envURL, raw)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%s must not carry credentials; set %s and %s instead", envURL, envUsername, envPassword)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%s must not have a query or fragment", envURL)
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// cgnat is 100.64.0.0/10: carrier-grade NAT, and the range Tailscale gives
// its devices, whose traffic WireGuard already encrypts.
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// isLocalHost reports whether host is loopback, link-local, private or in the
// CGNAT range, where a plain-http CalDAV server (Radicale on the LAN or the
// tailnet, say) is acceptable; mcp-llm-proxy and mcp-network count these
// ranges as local too. A name is resolved; it counts as local only if every
// address it has is.
func isLocalHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ips := []net.IP{net.ParseIP(host)}
	if ips[0] == nil {
		resolved, err := net.LookupIP(host)
		if err != nil || len(resolved) == 0 {
			return false
		}
		ips = resolved
	}
	for _, ip := range ips {
		if !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !cgnat.Contains(ip) {
			return false
		}
	}
	return true
}

// newHTTPClient builds the client the CalDAV requests go through. Redirects
// are followed only on the configured scheme and host: a server that sent the
// requests elsewhere could otherwise collect the account's password.
func newHTTPClient(endpoint *url.URL) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 60 * time.Second
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != endpoint.Scheme || req.URL.Host != endpoint.Host {
				return fmt.Errorf("refusing to follow a redirect to %s://%s: the CalDAV server is %s", req.URL.Scheme, req.URL.Host, endpoint.Host)
			}
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return nil
		},
	}
}

// davHTTPClient is the webdav.HTTPClient go-webdav sends every request
// through. It adds Basic auth, caps the response body, and records the
// response status for callers that need it (see withStatus): go-webdav's own
// error type for a non-2xx answer is internal to it.
type davHTTPClient struct {
	client             *http.Client
	username, password string
}

var _ webdav.HTTPClient = (*davHTTPClient)(nil)

func (c *davHTTPClient) Do(req *http.Request) (*http.Response, error) {
	if c.username != "" {
		req.SetBasicAuth(c.username, c.password)
	}
	// gosec's taint analysis sees a caller-built request reach Do. Its host
	// is always the one in DROIDMCP_CALDAV_URL: go-webdav resolves every path
	// against it, tool arguments only supply paths (checked by
	// resolveCalendar and eventCalendar), and newHTTPClient refuses redirects
	// to another host.
	resp, err := c.client.Do(req) // #nosec G704 -- host set by DROIDMCP_CALDAV_URL, see above
	if err != nil {
		return nil, err
	}
	if s, ok := req.Context().Value(statusKey{}).(*statusRecorder); ok {
		s.code = resp.StatusCode
	}
	resp.Body = &cappedBody{ReadCloser: resp.Body, remaining: maxResponseBytes + 1}
	return resp, nil
}

// cappedBody fails the read that takes a body past maxResponseBytes. It
// allows one byte more than the cap, so a body of exactly the cap still ends
// in io.EOF while a longer one fails as soon as that extra byte arrives.
type cappedBody struct {
	io.ReadCloser
	remaining int64 // maxResponseBytes + 1 minus what has been read
}

func (b *cappedBody) Read(p []byte) (int, error) {
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	if b.remaining <= 0 {
		return 0, errResponseTooLarge
	}
	return n, err
}

// statusKey is the context key withStatus keeps its recorder under.
type statusKey struct{}

// statusRecorder holds the status of the last response to a request made
// with its context.
type statusRecorder struct{ code int }

// withStatus returns a context whose requests record their response status in
// the returned recorder.
func withStatus(ctx context.Context) (context.Context, *statusRecorder) {
	s := &statusRecorder{}
	return context.WithValue(ctx, statusKey{}, s), s
}

// calendars returns the account's calendars that hold events, from the cache
// unless it is stale or refresh is set.
func (s *service) calendars(ctx context.Context, refresh bool) ([]caldav.Calendar, error) {
	s.mu.Lock()
	if !refresh && s.cached != nil && s.now().Sub(s.fetched) < calendarCacheTTL {
		cals := s.cached
		s.mu.Unlock()
		return cals, nil
	}
	s.mu.Unlock()

	cals, err := s.discover(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cached, s.fetched = cals, s.now()
	s.mu.Unlock()
	return cals, nil
}

// discover finds the calendars the usual way — current-user-principal, then
// its calendar-home-set, then the calendars in it — and, when that fails,
// treats the configured URL as the home set or as a calendar itself, so a URL
// copied from a calendar's settings works too.
func (s *service) discover(ctx context.Context) ([]caldav.Calendar, error) {
	cals, err := s.discoverFromPrincipal(ctx)
	if err != nil {
		direct, derr := s.client.FindCalendars(ctx, s.endpoint.Path)
		if len(direct) == 0 {
			if derr == nil {
				derr = errNoCalendars
			}
			return nil, fmt.Errorf("CalDAV discovery at %s failed: %w (and as a calendar URL: %v)", s.endpoint.Redacted(), err, derr)
		}
		cals = direct
	}
	events := cals[:0]
	for _, c := range cals {
		if holdsEvents(c) {
			events = append(events, c)
		}
	}
	if len(events) == 0 {
		return nil, errNoCalendars
	}
	return events, nil
}

// discoverFromPrincipal follows the standard discovery chain from the configured
// URL: the account's principal (RFC 5397), its calendar home set and the
// calendars in it (RFC 4791).
func (s *service) discoverFromPrincipal(ctx context.Context) ([]caldav.Calendar, error) {
	principal, err := s.client.FindCurrentUserPrincipal(ctx)
	if err != nil {
		return nil, fmt.Errorf("current-user-principal: %w", err)
	}
	home, err := s.client.FindCalendarHomeSet(ctx, principal)
	if err != nil {
		return nil, fmt.Errorf("calendar-home-set of %s: %w", principal, err)
	}
	// FindCalendars returns the calendars it could decode alongside the
	// errors of those it could not; the readable ones are enough.
	cals, err := s.client.FindCalendars(ctx, home)
	if len(cals) == 0 {
		if err == nil {
			err = errNoCalendars
		}
		return nil, fmt.Errorf("calendars in %s: %w", home, err)
	}
	return cals, nil
}

// holdsEvents reports whether a calendar accepts VEVENTs. An empty
// supported-calendar-component-set means every component type.
func holdsEvents(c caldav.Calendar) bool {
	if len(c.SupportedComponentSet) == 0 {
		return true
	}
	for _, comp := range c.SupportedComponentSet {
		if strings.EqualFold(comp, "VEVENT") {
			return true
		}
	}
	return false
}

// calendarName is how a calendar is shown to the caller: its display name, or
// the last segment of its path when it has none.
func calendarName(c caldav.Calendar) string {
	if c.Name != "" {
		return c.Name
	}
	return path.Base(strings.TrimSuffix(c.Path, "/"))
}

// resolveCalendar finds the calendar ref names: its path, its display name
// (case-insensitively) or the last segment of its path.
func (s *service) resolveCalendar(ctx context.Context, ref string) (caldav.Calendar, error) {
	cals, err := s.calendars(ctx, false)
	if err != nil {
		return caldav.Calendar{}, err
	}
	if c, err := pickCalendar(cals, ref); err == nil || !isNotFound(err) {
		return c, err
	}
	// The calendar may have been created after the list was cached.
	if cals, err = s.calendars(ctx, true); err != nil {
		return caldav.Calendar{}, err
	}
	return pickCalendar(cals, ref)
}

// notFoundError says that no calendar matches a reference. resolveCalendar
// discovers the calendars again on this one only: a reference that matches
// several would be just as ambiguous in a fresh list.
type notFoundError struct{ msg string }

func (e *notFoundError) Error() string { return e.msg }

func isNotFound(err error) bool {
	var nf *notFoundError
	return errors.As(err, &nf)
}

// pickCalendar finds the calendar ref names among cals. A path is unique, so it
// wins over any name; a name several calendars share is an error that lists
// their paths.
func pickCalendar(cals []caldav.Calendar, ref string) (caldav.Calendar, error) {
	ref = strings.TrimSpace(ref)
	var byName []caldav.Calendar
	for _, c := range cals {
		if strings.TrimSuffix(c.Path, "/") == strings.TrimSuffix(ref, "/") {
			return c, nil
		}
		if strings.EqualFold(calendarName(c), ref) || strings.EqualFold(path.Base(strings.TrimSuffix(c.Path, "/")), ref) {
			byName = append(byName, c)
		}
	}
	switch len(byName) {
	case 1:
		return byName[0], nil
	case 0:
		return caldav.Calendar{}, &notFoundError{fmt.Sprintf("no calendar named %q; the account has: %s", ref, describeCalendars(cals))}
	default:
		return caldav.Calendar{}, fmt.Errorf("%q names several calendars; give the path instead: %s", ref, describeCalendars(byName))
	}
}

func describeCalendars(cals []caldav.Calendar) string {
	parts := make([]string, len(cals))
	for i, c := range cals {
		parts[i] = fmt.Sprintf("%q (%s)", calendarName(c), c.Path)
	}
	return strings.Join(parts, ", ")
}

// writableCalendar returns the calendar new events go to: ref when given,
// else DROIDMCP_CALENDAR_DEFAULT, else the first calendar the account may
// write to.
func (s *service) writableCalendar(ctx context.Context, ref string) (caldav.Calendar, error) {
	if ref == "" {
		ref = s.defaultCalendar
	}
	if ref != "" {
		c, err := s.resolveCalendar(ctx, ref)
		if err != nil {
			return c, err
		}
		if c.ReadOnly {
			return c, fmt.Errorf("calendar %q is read-only for this account", calendarName(c))
		}
		return c, nil
	}
	cals, err := s.calendars(ctx, false)
	if err != nil {
		return caldav.Calendar{}, err
	}
	for _, c := range cals {
		if !c.ReadOnly {
			return c, nil
		}
	}
	return caldav.Calendar{}, errors.New("every calendar of the account is read-only")
}

// selectCalendars resolves a comma-separated list of calendar references, or
// returns every calendar when refs is empty.
func (s *service) selectCalendars(ctx context.Context, refs string) ([]caldav.Calendar, error) {
	if strings.TrimSpace(refs) == "" {
		return s.calendars(ctx, false)
	}
	var out []caldav.Calendar
	seen := map[string]bool{}
	for _, ref := range strings.Split(refs, ",") {
		if strings.TrimSpace(ref) == "" {
			continue
		}
		c, err := s.resolveCalendar(ctx, ref)
		if err != nil {
			return nil, err
		}
		if !seen[c.Path] {
			seen[c.Path] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// eventCalendar validates an event id — the path list_events and create_event
// return — and returns the calendar it lives in. The id must be a clean
// absolute path inside one of the account's calendars: it is sent to the
// server as is, so anything else could reach other resources on the server.
func (s *service) eventCalendar(ctx context.Context, id string) (caldav.Calendar, error) {
	if !strings.HasPrefix(id, "/") || path.Clean(id) != id || strings.ContainsAny(id, "?#\x00") {
		return caldav.Calendar{}, fmt.Errorf("id %q is not an event id: use the id list_events or create_event returned (a path such as /calendars/me/home/abc.ics)", id)
	}
	for _, refresh := range []bool{false, true} {
		cals, err := s.calendars(ctx, refresh)
		if err != nil {
			return caldav.Calendar{}, err
		}
		for _, c := range cals {
			dir := strings.TrimSuffix(c.Path, "/") + "/"
			if strings.HasPrefix(id, dir) && len(id) > len(dir) && !strings.Contains(id[len(dir):], "/") {
				return c, nil
			}
		}
	}
	return caldav.Calendar{}, fmt.Errorf("id %q is not in any calendar of the account", id)
}
