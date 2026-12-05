package fleetrun

import "time"

// Day is one local day's spend across the window's lanes.
type Day struct {
	// Date is the day's local midnight.
	Date    time.Time
	Credits float64
	// Top is the title of the session that spent the most that day.
	Top string
}

// maxDays bounds ByDay on a long history: the newest days are kept.
const maxDays = 366

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func (l *Lane) charge(at time.Time, model string, credits float64) {
	if credits == 0 {
		return
	}
	if l.days == nil {
		l.days, l.models = map[time.Time]float64{}, map[string]float64{}
	}
	l.days[midnight(at)] += credits
	if model != "" {
		l.models[model] += credits
	}
}

// byDay sums the lanes' daily spend over every day from the window's start
// (the first spend, on an all-history window) to its end.
func byDay(lanes []Lane, w Window, now time.Time) []Day {
	sum, top := map[time.Time]float64{}, map[time.Time]float64{}
	title := map[time.Time]string{}
	var first time.Time
	for _, l := range lanes {
		for d, v := range l.days {
			sum[d] += v
			if v > top[d] {
				top[d], title[d] = v, l.Title
			}
			if first.IsZero() || d.Before(first) {
				first = d
			}
		}
	}
	if !w.From.IsZero() {
		first = midnight(w.From.In(now.Location()))
	}
	if first.IsZero() {
		return nil
	}
	end := w.To
	if end.IsZero() || end.After(now) {
		end = now
	}
	last := midnight(end.Add(-time.Nanosecond).In(now.Location()))
	if floor := last.AddDate(0, 0, 1-maxDays); first.Before(floor) {
		first = floor
	}
	var out []Day
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		out = append(out, Day{Date: d, Credits: sum[d], Top: title[d]})
	}
	return out
}
