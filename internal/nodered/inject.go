package nodered

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Node-RED's inject node stores its schedule in two fields: repeat (an
// interval in seconds) and crontab. Its editor writes two crontab shapes,
// which Go-RED has dedicated modes for; anything else is a plain cron
// expression.
//
//	"MM HH * * DAYS"          at a specific time    -> repeat "time"
//	"*/N H1[-H2] * * DAYS"    interval between times -> repeat "between"
var (
	cronAtTime  = regexp.MustCompile(`^(\d{1,2}) (\d{1,2}) \* \* (\*|[0-7](?:,[0-7])*)$`)
	cronBetween = regexp.MustCompile(`^\*/(\d{1,2}) (\d{1,2})(?:-(\d{1,2}))? \* \* (\*|[0-7](?:,[0-7])*)$`)
)

// importInjectSchedule fills the Go-RED repeat fields of c from a Node-RED
// inject node.
func importInjectSchedule(raw Raw, c map[string]interface{}) {
	if delay := num(raw["onceDelay"]); delay > 0 && boolean(raw["once"]) {
		c["onceDelay"] = delay * 1000
	}
	crontab := strings.Join(strings.Fields(str(raw["crontab"])), " ")
	if crontab == "" {
		if repeat := num(raw["repeat"]); repeat > 0 {
			c["repeat"] = "interval"
			c["interval"] = repeat * 1000
		} else {
			c["repeat"] = "none"
		}
		return
	}
	if m := cronAtTime.FindStringSubmatch(crontab); m != nil {
		minute, _ := strconv.Atoi(m[1])
		hour, _ := strconv.Atoi(m[2])
		if minute < 60 && hour < 24 {
			c["repeat"] = "time"
			c["at"] = fmt.Sprintf("%02d:%02d", hour, minute)
			c["days"] = m[3]
			return
		}
	}
	if m := cronBetween.FindStringSubmatch(crontab); m != nil {
		every, _ := strconv.Atoi(m[1])
		start, _ := strconv.Atoi(m[2])
		last := start
		if m[3] != "" {
			last, _ = strconv.Atoi(m[3])
		}
		if every >= 1 && every <= 59 && start <= last && last < 24 {
			c["repeat"] = "between"
			c["betweenEvery"] = float64(every)
			c["betweenStart"] = float64(start)
			c["betweenEnd"] = float64(last + 1)
			c["days"] = m[4]
			return
		}
	}
	c["repeat"] = "cron"
	c["crontab"] = crontab
}

// exportInjectSchedule writes Node-RED's repeat, crontab and onceDelay for
// a Go-RED inject config. A config without repeat is an interval config
// from before the repeat modes (interval 0 meaning none).
func exportInjectSchedule(c map[string]interface{}, out Raw) {
	out["repeat"], out["crontab"] = "", ""
	out["onceDelay"] = str(num(c["onceDelay"]) / 1000)
	days := nodeRedDays(str(c["days"]))
	switch str(c["repeat"]) {
	case "", "interval":
		if interval := num(c["interval"]); interval > 0 {
			out["repeat"] = str(interval / 1000)
		}
	case "time":
		hour, minute, ok := strings.Cut(str(c["at"]), ":")
		if ok {
			h, _ := strconv.Atoi(hour)
			m, _ := strconv.Atoi(minute)
			out["crontab"] = fmt.Sprintf("%02d %02d * * %s", m, h, days)
		}
	case "between":
		start, end := int(num(c["betweenStart"])), int(num(c["betweenEnd"]))
		hours := strconv.Itoa(start)
		switch {
		case end-1 > start:
			hours = fmt.Sprintf("%d-%d", start, end-1)
		case end < start && end == 0:
			hours = fmt.Sprintf("%d-23", start)
		case end < start:
			hours = fmt.Sprintf("%d-23,0-%d", start, end-1)
		}
		out["crontab"] = fmt.Sprintf("*/%d %s * * %s", int(num(c["betweenEvery"])), hours, days)
	case "cron":
		out["crontab"] = str(c["crontab"])
	}
}

// nodeRedDays turns a cron weekday field into what Node-RED's inject editor
// reads back: "*" or a comma-separated list of 0-6 (no ranges).
func nodeRedDays(days string) string {
	days = strings.TrimSpace(days)
	if days == "" || days == "*" {
		return "*"
	}
	var set [7]bool
	for _, part := range strings.Split(days, ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		a, errA := strconv.Atoi(lo)
		b := a
		var errB error
		if isRange {
			b, errB = strconv.Atoi(hi)
		}
		if errA != nil || errB != nil {
			return days
		}
		for d := a; d <= b; d++ {
			set[d%7] = true
		}
	}
	var list []string
	for d, on := range set {
		if on {
			list = append(list, strconv.Itoa(d))
		}
	}
	if len(list) == 7 {
		return "*"
	}
	return strings.Join(list, ",")
}
