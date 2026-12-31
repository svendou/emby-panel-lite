package main

import (
	"errors"
	"strings"
	"time"
	_ "time/tzdata"
)

const defaultZone = "Asia/Shanghai"

var viewZone, _ = time.LoadLocation(defaultZone)

func routingZone(raw string) (*time.Location, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		name = defaultZone
	}
	if name != "UTC" && (!strings.Contains(name, "/") || strings.HasPrefix(name, "posix/") || strings.HasPrefix(name, "right/")) {
		return nil, errors.New("expected an IANA time zone or UTC")
	}
	return time.LoadLocation(name)
}

// Civil dates are consecutive integers even on 23- and 25-hour days.
func localDay(t time.Time) int64 {
	y, m, d := t.In(viewZone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400
}
func dayStart(day int64) int64 {
	y, m, d := time.Unix(day*86400, 0).UTC().Date()
	at := time.Date(y, m, d, 0, 0, 0, 0, viewZone).Unix()
	if localDay(time.Unix(at, 0)) == day && localDay(time.Unix(at-1, 0)) < day {
		return at
	}
	// Some zones advance or repeat the clock at midnight.
	lo, hi := (day-1)*86400, (day+1)*86400
	for lo < hi {
		mid := lo + (hi-lo)/2
		if localDay(time.Unix(mid, 0)) < day {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

func zoneKey() string {
	if viewZone.String() == defaultZone {
		return ""
	}
	return viewZone.String()
}
func periodKey(key string) string {
	if z := zoneKey(); z != "" {
		return z + "|" + key
	}
	return key
}

// Duration-based protection and completed titles remain valid across zone
// changes. Wall-clock feedback cannot safely be moved to a different slot.
func (st *policyState) useZone() {
	if st.Zone == zoneKey() {
		return
	}
	st.Zone = zoneKey()
	st.Pending = nil
	st.Preferences = nil
	st.Recovered = [12]bool{}
	st.Risk = false
	st.Total, st.Days, st.Weight, st.Decayed = 0, 0, 0, 0
	for i := range st.Effects {
		st.Effects[i].Feedback = 0
	}
}
