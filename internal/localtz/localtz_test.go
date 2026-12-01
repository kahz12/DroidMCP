package localtz

import (
	"testing"
	"time"

	_ "time/tzdata"
)

const testEnv = "DROIDMCP_TEST_TZ"

func TestLocation(t *testing.T) {
	prev := AndroidZone
	t.Cleanup(func() { AndroidZone = prev })
	AndroidZone = func() string { return "Europe/Madrid" }

	t.Setenv(testEnv, "America/Bogota")
	if loc, err := Location(testEnv); err != nil || loc.String() != "America/Bogota" {
		t.Errorf("%s: %v, %v", testEnv, loc, err)
	}
	t.Setenv(testEnv, "Mars/Olympus_Mons")
	if _, err := Location(testEnv); err == nil {
		t.Error("accepted an unknown zone")
	}

	t.Setenv(testEnv, "")
	t.Setenv("TZ", "")
	if loc, _ := Location(testEnv); loc.String() != "Europe/Madrid" {
		t.Errorf("Android zone not used: %v", loc)
	}
	AndroidZone = func() string { return "" }
	if loc, _ := Location(testEnv); loc != time.Local {
		t.Errorf("without getprop: %v, want time.Local", loc)
	}
	AndroidZone = func() string { return "Not/A_Zone" }
	if loc, _ := Location(testEnv); loc != time.Local {
		t.Errorf("with a bad Android zone: %v, want time.Local", loc)
	}
	AndroidZone = func() string { return "Europe/Madrid" }
	for _, tz := range []string{"America/Lima", ":America/Lima"} {
		t.Setenv("TZ", tz)
		if loc, _ := Location(testEnv); loc.String() != "America/Lima" {
			t.Errorf("TZ=%s: %v, want America/Lima", tz, loc)
		}
	}
	t.Setenv("TZ", "/no/such/zoneinfo")
	if loc, _ := Location(testEnv); loc != time.Local {
		t.Errorf("with TZ set to something LoadLocation cannot read: %v, want time.Local", loc)
	}
}
