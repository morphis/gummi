package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Words is a cron line as a person says it, for the shapes the presets
// compile to; any other line is quoted as it stands.
func Words(cron string) string {
	f := strings.Fields(cron)
	switch cron {
	case "@hourly":
		return "Every hour"
	case "@daily", "@midnight":
		return "Every day 00:00"
	case "@weekly":
		return "Every Sun 00:00"
	}
	if len(f) != 5 || f[2] != "*" || f[3] != "*" {
		return "Cron " + cron
	}
	if n, ok := strings.CutPrefix(f[0], "*/"); ok && f[1] == "*" && f[4] == "*" {
		return "Every " + n + " min"
	}
	m, err := strconv.Atoi(f[0])
	if err != nil {
		return "Cron " + cron
	}
	if f[1] == "*" && f[4] == "*" {
		return "Every hour"
	}
	if n, ok := strings.CutPrefix(f[1], "*/"); ok && f[4] == "*" {
		return "Every " + n + " h"
	}
	h, err := strconv.Atoi(f[1])
	if err != nil {
		return "Cron " + cron
	}
	at := fmt.Sprintf("%02d:%02d", h, m)
	if f[4] == "*" {
		return "Every day " + at
	}
	if f[4] == "1-5" {
		return "Weekdays " + at
	}
	if d, err := strconv.Atoi(f[4]); err == nil && d >= 0 && d <= 7 {
		return "Every " + time.Weekday(d % 7).String()[:3] + " " + at
	}
	return "Cron " + cron
}
