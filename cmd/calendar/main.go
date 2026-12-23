// Command calendar provides an MCP server for calendar events on a CalDAV
// server (RFC 4791): Nextcloud, Radicale, Baïkal, iCloud, Fastmail or any
// other. Termux:API has no calendar commands, and Android's calendar provider
// is out of an app's reach without root, so the events live on the CalDAV
// account the phone's calendar syncs with (through DAVx⁵ or the provider's
// own app): an event created here appears on the phone at its next sync.
//
// The server holds the account's credentials and can create, change and
// delete events, so over HTTP it refuses to start without an API key. The
// CalDAV address comes only from the environment; tool arguments choose
// calendars and events on that server, never another host.
package main

import (
	"context"
	"os"
	"time"

	// Embedded zone database: Termux has no /usr/share/zoneinfo, and events
	// name their zones by TZID.
	_ "time/tzdata"

	"github.com/kahz12/droidmcp/internal/buildinfo"
	"github.com/kahz12/droidmcp/internal/config"
	"github.com/kahz12/droidmcp/internal/core"
	"github.com/kahz12/droidmcp/internal/localtz"
	"github.com/kahz12/droidmcp/internal/logger"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	envURL      = "DROIDMCP_CALDAV_URL"
	envUsername = "DROIDMCP_CALDAV_USERNAME"
	envPassword = "DROIDMCP_CALDAV_PASSWORD" // #nosec G101 -- the variable's name, not a password
	envDefault  = "DROIDMCP_CALENDAR_DEFAULT"
	envTZ       = "DROIDMCP_CALENDAR_TZ"

	// startupCheckTimeout bounds the discovery run at startup.
	startupCheckTimeout = 15 * time.Second
)

func main() {
	cfg, err := config.LoadConfig("calendar")
	if err != nil {
		logger.Fatal("Failed to load config", err)
	}

	apiKey := config.ResolveAPIKey("calendar")
	// Over stdio there is no listener, so only the launching process can reach it.
	if apiKey == "" && !cfg.Stdio() {
		logger.Log.Error("mcp-calendar holds the CalDAV account's password and can change its events; refusing to start without DROIDMCP_CALENDAR_KEY or DROIDMCP_API_KEY.")
		os.Exit(1)
	}
	loc, err := localtz.Location(envTZ)
	if err != nil {
		logger.Log.Error("mcp-calendar: invalid " + envTZ + ": " + err.Error())
		os.Exit(1)
	}
	svc, err = newService(serviceConfig{
		URL:             os.Getenv(envURL),
		Username:        os.Getenv(envUsername),
		Password:        os.Getenv(envPassword),
		DefaultCalendar: os.Getenv(envDefault),
		Location:        loc,
	})
	if err != nil {
		logger.Log.Error("mcp-calendar: " + err.Error())
		os.Exit(1)
	}

	// Check the account once, but do not refuse to start when it fails: a
	// phone often boots before it has a network, and every tool discovers
	// again on its own.
	ctx, cancel := context.WithTimeout(context.Background(), startupCheckTimeout)
	if cals, err := svc.calendars(ctx, true); err != nil {
		logger.Log.Warn("CalDAV account not reachable yet; tools will retry", "url", svc.endpoint.Redacted(), "error", err.Error())
	} else {
		logger.Info("CalDAV account ready", "url", svc.endpoint.Redacted(), "calendars", len(cals), "time_zone", loc.String())
	}
	cancel()

	server := core.NewDroidServer("mcp-calendar", buildinfo.Version)
	server.APIKey = apiKey
	registerTools(server)

	if err := server.Serve(cfg); err != nil {
		logger.Fatal("Server failed", err)
	}
}

const timeArgHelp = "RFC 3339 (2026-12-01T10:00:00+01:00), a local time without offset in the server's time zone (2026-12-01T10:00), or a date (2026-12-01)"

func registerTools(s *core.DroidServer) {
	timeout := mcp.WithNumber("timeout_seconds", mcp.Description("Per-call timeout. Default 30s, max 120s"))

	s.MCPServer.AddTool(mcp.NewTool("list_calendars",
		mcp.WithDescription("List the account's calendars that hold events. Returns {time_zone, calendars: [{path, name, description, color, read_only, default}]}. `default` marks where create_event puts events when no calendar is given."),
		timeout,
	), handleListCalendars)

	s.MCPServer.AddTool(mcp.NewTool("list_events",
		mcp.WithDescription("List the events that meet a time range, recurring events expanded into their occurrences, sorted by start. Each has an `id` (use it with update_event and delete_event), calendar, summary, description, location, start, end, all_day and, for an occurrence of a series, recurrence_id. All-day events have dates and `end` is their last day. Times are in the server's time zone."),
		mcp.WithString("start", mcp.Description("Range start: "+timeArgHelp+". Default: now")),
		mcp.WithString("end", mcp.Description("Range end: same formats; a date covers that whole day. Default: 7 days after start. Max range 366 days")),
		mcp.WithString("calendar", mcp.Description("Only this calendar (name or path). Default: every calendar")),
		mcp.WithString("query", mcp.Description("Keep only events whose summary, description or location contains this text (case-insensitive)")),
		mcp.WithNumber("max_results", mcp.Description("Maximum events returned. Default 200, max 1000")),
		timeout,
	), handleListEvents)

	s.MCPServer.AddTool(mcp.NewTool("create_event",
		mcp.WithDescription("Create an event. A date as start makes an all-day event (end, also a date, is its last day); a time makes a timed event that ends at `end`, after `duration_minutes`, or one hour later. Returns {created, event} with the new event's id."),
		mcp.WithString("summary", mcp.Required(), mcp.Description("Title of the event")),
		mcp.WithString("start", mcp.Required(), mcp.Description("Start: "+timeArgHelp)),
		mcp.WithString("end", mcp.Description("End time, or the last day of an all-day event")),
		mcp.WithNumber("duration_minutes", mcp.Description("Length of a timed event, instead of end")),
		mcp.WithString("description", mcp.Description("Optional notes")),
		mcp.WithString("location", mcp.Description("Optional location")),
		mcp.WithString("calendar", mcp.Description("Calendar (name or path). Default: DROIDMCP_CALENDAR_DEFAULT, or the first writable calendar")),
		timeout,
	), handleCreateEvent)

	s.MCPServer.AddTool(mcp.NewTool("update_event",
		mcp.WithDescription("Change an event by the id list_events or create_event returned. Only the fields given change; an empty description or location removes it, and a new start alone keeps the event's length. For a recurring event the whole series changes: start and end give the new times of the occurrence on that day, every occurrence takes that time of day and length, and the days of the series stay. The event returned is then the first of the series. Fails if the event was changed elsewhere since it was read."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Event id")),
		mcp.WithString("summary", mcp.Description("New title")),
		mcp.WithString("start", mcp.Description("New start: "+timeArgHelp+". For a recurring event, on the day of one of its occurrences")),
		mcp.WithString("end", mcp.Description("New end, or the last day of an all-day event")),
		mcp.WithNumber("duration_minutes", mcp.Description("New length of a timed event, instead of end")),
		mcp.WithString("description", mcp.Description("New notes (empty removes them)")),
		mcp.WithString("location", mcp.Description("New location (empty removes it)")),
		timeout,
	), handleUpdateEvent)

	s.MCPServer.AddTool(mcp.NewTool("delete_event",
		mcp.WithDescription("Delete an event by its id, then read it back to confirm it is gone. Deleting a recurring event deletes the whole series. Returns {deleted, verified, id, summary, calendar, series}."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Event id")),
		timeout,
	), handleDeleteEvent)

	s.MCPServer.AddTool(mcp.NewTool("check_availability",
		mcp.WithDescription("Free and busy time in a range: busy blocks (merged, with the events in each) and free slots of at least min_free_minutes, optionally only within day_start–day_end each day. Cancelled and transparent (\"free\") events do not block time; all-day events only when marked busy."),
		mcp.WithString("start", mcp.Description("Range start: "+timeArgHelp+". Default: now")),
		mcp.WithString("end", mcp.Description("Range end; a date covers that whole day. Default: 24 hours after start. Max range 62 days")),
		mcp.WithString("calendars", mcp.Description("Comma-separated calendars (names or paths) to consider. Default: every calendar")),
		mcp.WithNumber("min_free_minutes", mcp.Description("Shortest free slot to report. Default 30")),
		mcp.WithString("day_start", mcp.Description("Only report free time after this time of day (HH:MM), e.g. 09:00. Needs day_end")),
		mcp.WithString("day_end", mcp.Description("Only report free time before this time of day (HH:MM), e.g. 18:00")),
		timeout,
	), handleCheckAvailability)
}
