// Package localtz picks the time zone a server reads and reports wall-clock
// times in. A Go binary does not see Android's zone by itself: there is no
// /etc/localtime, and Go's time.Local for android is always UTC, whatever TZ
// says. Without this, mcp-automation's "0 8 * * *" would fire at 08:00 UTC and
// mcp-calendar would show a 09:00 meeting at 07:00.
//
// Termux has no /usr/share/zoneinfo either, so the servers that use this
// import time/tzdata for LoadLocation to find the zones.
package localtz

import (
	"os"
	"os/exec"
	"strings"
	"time"
)

// AndroidZone reads the zone Android is set to, or "" when getprop is
// unavailable (any non-Android host). Tests replace it.
var AndroidZone = func() string {
	out, err := exec.Command("getprop", "persist.sys.timezone").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Location returns the zone named by the environment variable envName, then by
// TZ, then Android's own setting, and time.Local when none is usable. A bad
// value in envName is an error, since the operator named that zone on purpose;
// a TZ or Android zone LoadLocation cannot read falls through to time.Local.
func Location(envName string) (*time.Location, error) {
	if name := strings.TrimSpace(os.Getenv(envName)); name != "" {
		return time.LoadLocation(name)
	}
	if tz := os.Getenv("TZ"); tz != "" {
		if loc, err := time.LoadLocation(strings.TrimPrefix(tz, ":")); err == nil {
			return loc, nil
		}
		return time.Local, nil
	}
	if name := AndroidZone(); name != "" {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc, nil
		}
	}
	return time.Local, nil
}
