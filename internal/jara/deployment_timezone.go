package jara

import (
	"os"
	"regexp"
	"strings"
	"time"
)

// The deployment records the timezone of the device that set it up as
// JARA_TIMEZONE; the container runs with it as TZ, so agents, schedules and
// timestamps use local time instead of UTC.
const timezoneSetting = "JARA_TIMEZONE"

var timezoneNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)

// validTimezone accepts IANA names such as Europe/Prague or UTC.
func validTimezone(name string) bool {
	if len(name) > 64 || !timezoneNameRE.MatchString(name) || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// localTimezone names this device's timezone, or "" when it is unknown.
func localTimezone() string {
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" {
		if validTimezone(tz) {
			return tz
		}
		return ""
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, found := strings.Cut(target, "zoneinfo/"); found && validTimezone(name) {
			return name
		}
	}
	if data, err := os.ReadFile("/etc/timezone"); err == nil {
		if name := strings.TrimSpace(string(data)); validTimezone(name) {
			return name
		}
	}
	return ""
}

// addMissingTimezone records this device's timezone when the deployment has
// none yet. It never replaces a timezone the deployment already has.
func addMissingTimezone(env []byte, settings map[string]string) ([]byte, bool) {
	if settings[timezoneSetting] != "" {
		return env, false
	}
	tz := localTimezone()
	if tz == "" {
		return env, false
	}
	settings[timezoneSetting] = tz
	return setEnvSetting(env, timezoneSetting, tz), true
}
