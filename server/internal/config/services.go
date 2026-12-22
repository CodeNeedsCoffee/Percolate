package config

import (
	"fmt"
	"strconv"
)

// Services are the optional settings for features that reach outside the server.
type Services struct {
	SMTP        SMTP
	KindleMaxMB int    // largest book sent by email
	Firebase    string // path to a service account file; empty turns push off
	PluginDir   string // empty turns plugins off
	// UnconfinedPlugins lets plugins run on a kernel that can't restrict what they read.
	UnconfinedPlugins bool
	Contact           string // given to Open Library so they can reach the host; optional
	LookupOff         bool
	UpdateRepo        string // "owner/name" on GitHub; empty turns the update check off
	NightHour         int    // hour of the day, server time, when nightly conversion runs
}

// SMTP is the mail account books are sent from.
type SMTP struct {
	Host, Port, User, Password, From, Name string
}

// On says whether mail can be sent.
func (s SMTP) On() bool { return s.Host != "" && s.From != "" }

const upstream = "CodeNeedsCoffee/Percolate"

func loadServices(getenv func(string) string) (Services, []error) {
	var errs []error
	number := func(name string, fallback, low, high int) int {
		v := getenv(name)
		if v == "" {
			return fallback
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < low || n > high {
			errs = append(errs, fmt.Errorf("%s must be a number from %d to %d, not %q", name, low, high, v))
			return fallback
		}
		return n
	}
	s := Services{
		SMTP: SMTP{
			Host: getenv("SMTP_HOST"), Port: or(getenv("SMTP_PORT"), "587"), User: getenv("SMTP_USER"),
			Password: or(getenv("SMTP_PASSWORD"), getenv("SMTP_PASS")),
			From:     or(getenv("SMTP_FROM"), getenv("SMTP_USER")),
			Name:     or(getenv("SMTP_NAME"), or(getenv("PERCOLATE_NAME"), "Percolate")),
		},
		KindleMaxMB:       number("PERCOLATE_KINDLE_MAX_MB", 25, 1, 200),
		Firebase:          getenv("FIREBASE_SERVICE_ACCOUNT_FILE"),
		PluginDir:         getenv("PERCOLATE_PLUGIN_DIR"),
		UnconfinedPlugins: getenv("PERCOLATE_PLUGINS_UNCONFINED") == "yes",
		Contact:           getenv("PERCOLATE_CONTACT"),
		LookupOff:         getenv("PERCOLATE_LOOKUP") == "off",
		UpdateRepo:        or(getenv("PERCOLATE_UPDATE_REPO"), upstream),
		NightHour:         number("PERCOLATE_NIGHT_HOUR", 3, 0, 23),
	}
	if getenv("PERCOLATE_UPDATE_CHECK") == "off" {
		s.UpdateRepo = ""
	}
	return s, errs
}
