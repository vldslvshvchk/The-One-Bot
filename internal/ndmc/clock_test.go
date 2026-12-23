package ndmc

import (
	"testing"
	"time"
)

func TestParseClockLocation(t *testing.T) {
	nowUTC := time.Date(2026, 12, 23, 17, 1, 51, 0, time.UTC)

	cases := []struct {
		name    string
		out     string
		wantOff int
		wantOK  bool
	}{
		{
			name:    "iana timezone",
			out:     "timezone: Europe/Moscow\ndate: Wed Dec 23 20:01:49 2026\n",
			wantOff: 3 * 3600,
			wantOK:  true,
		},
		{
			name:    "utc offset seconds",
			out:     "utc-offset: 10800\n",
			wantOff: 3 * 3600,
			wantOK:  true,
		},
		{
			name:    "utc offset hh:mm",
			out:     "utc-offset: +05:30\n",
			wantOff: 5*3600 + 30*60,
			wantOK:  true,
		},
		{
			name:    "rfc3339 date",
			out:     "date: 2026-12-23T20:01:49+03:00\n",
			wantOff: 3 * 3600,
			wantOK:  true,
		},
		{
			name:    "wall clock diff vs utc",
			out:     "date: Wed Dec 23 20:01:49 2026\n",
			wantOff: 3 * 3600,
			wantOK:  true,
		},
		{
			name:    "garbage input",
			out:     "hello world\n",
			wantOK:  false,
		},
	}

	for _, tc := range cases {
		loc, ok := ParseClockLocation(tc.out, nowUTC)
		if ok != tc.wantOK {
			t.Errorf("%s: ok=%v, want %v", tc.name, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		_, gotOff := nowUTC.In(loc).Zone()
		if gotOff != tc.wantOff {
			t.Errorf("%s: offset=%d, want %d (loc=%s)", tc.name, gotOff, tc.wantOff, loc)
		}
	}
}

func TestParsePOSIXTZ(t *testing.T) {
	loc, ok := ParsePOSIXTZ("MSK-3")
	if !ok {
		t.Fatal("expected MSK-3 to parse")
	}
	if _, off := time.Now().In(loc).Zone(); off != 3*3600 {
		t.Fatalf("MSK-3 offset=%d, want %d", off, 3*3600)
	}

	loc, ok = ParsePOSIXTZ("EST5")
	if !ok {
		t.Fatal("expected EST5 to parse")
	}
	if _, off := time.Now().In(loc).Zone(); off != -5*3600 {
		t.Fatalf("EST5 offset=%d, want %d", off, -5*3600)
	}

	loc, ok = ParsePOSIXTZ("IST-5:30")
	if !ok {
		t.Fatal("expected IST-5:30 to parse")
	}
	if _, off := time.Now().In(loc).Zone(); off != 5*3600+30*60 {
		t.Fatalf("IST-5:30 offset=%d, want %d", off, 5*3600+30*60)
	}
}
