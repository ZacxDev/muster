package cronspec

import (
	"strconv"
	"strings"
)

// Describe is expr in plain words, for a person: "Weekdays at 09:00 UTC",
// "Every 15 minutes". It names only what it is sure of — a common shape it
// recognises exactly — and answers CustomWords for anything else (or for an
// expression Parse refuses), so a schedule is never described as something it
// is not. Times are UTC, as every cron here is, and say so.
//
// Recognised, field by field (minute hour day-of-month month day-of-week):
//
//   - minute `*` or `*/n` with n dividing 60, every other field `*`: "Every
//     minute" / "Every n minutes". A step that does not divide 60 (`*/7`)
//     does NOT fire evenly across the hour (…:56, then :00), so it is custom.
//   - minute a number m, hour `*`: "Every hour, on the hour" / "Every hour at
//     m minutes past".
//   - minute m, hour `*/n` with n dividing 24: "Every n hours from 00:mm UTC".
//   - minute m, hour h or a list h1,h2,…: "<days> at HH:MM UTC" (several:
//     "at 09:00 and 17:00 UTC"); hour a range a-b: "<days>, every hour from
//     HH:MM to HH:MM UTC".
//   - days: both day fields `*` "Every day"; day-of-week `1-5` "Weekdays",
//     `0,6` / `6,0` / `6,7` "Weekends", one day "Mondays", a list "Mondays,
//     Wednesdays and Fridays"; day-of-month one number n with day-of-week `*`
//     "On the nth of every month". The month field must be `*`.
func Describe(expr string) string {
	if _, err := Parse(expr); err != nil {
		return CustomWords
	}
	f := strings.Fields(expr)
	min, hour, dom, month, dow := f[0], f[1], f[2], f[3], f[4]
	if month != "*" {
		return CustomWords
	}
	allDays := dom == "*" && dow == "*"
	// Every n minutes.
	if hour == "*" && allDays {
		if min == "*" {
			return "Every minute"
		}
		if n, ok := stepOf(min); ok && 60%n == 0 {
			if n == 1 {
				return "Every minute"
			}
			return "Every " + strconv.Itoa(n) + " minutes"
		}
	}
	m, ok := number(min, 0, 59)
	if !ok {
		return CustomWords
	}
	days, ok := daysWords(dom, dow)
	if !ok {
		return CustomWords
	}
	switch {
	case hour == "*":
		every := "Every hour"
		if m == 0 {
			every += ", on the hour"
		} else {
			every += " at " + strconv.Itoa(m) + " minutes past"
		}
		if allDays {
			return every
		}
		return days + ", " + lowerFirst(every)
	case strings.HasPrefix(hour, "*/"):
		n, ok := stepOf(hour)
		if !ok || 24%n != 0 || !allDays {
			return CustomWords
		}
		if n == 1 {
			return Describe(min + " * * * *")
		}
		return "Every " + strconv.Itoa(n) + " hours from " + clock(0, m) + " UTC"
	case strings.Contains(hour, "-"):
		a, b, _ := strings.Cut(hour, "-")
		ha, ok1 := number(a, 0, 23)
		hb, ok2 := number(b, 0, 23)
		if !ok1 || !ok2 || ha >= hb {
			return CustomWords
		}
		return days + ", every hour from " + clock(ha, m) + " to " + clock(hb, m) + " UTC"
	}
	var times []string
	for _, h := range strings.Split(hour, ",") {
		n, ok := number(h, 0, 23)
		if !ok {
			return CustomWords
		}
		times = append(times, clock(n, m))
	}
	return days + " at " + andList(times) + " UTC"
}

// CustomWords is Describe's answer for a timetable it does not put in words.
const CustomWords = "On a custom timetable (UTC)"

var dayNames = [7]string{"Sundays", "Mondays", "Tuesdays", "Wednesdays", "Thursdays", "Fridays", "Saturdays"}

// daysWords is the day fields in words, ok false for a shape Describe does
// not name.
func daysWords(dom, dow string) (string, bool) {
	switch {
	case dom == "*" && dow == "*":
		return "Every day", true
	case dom != "*" && dow == "*":
		n, ok := number(dom, 1, 31)
		if !ok {
			return "", false
		}
		return "On the " + ordinal(n) + " of every month", true
	case dom != "*":
		return "", false
	}
	switch dow {
	case "1-5":
		return "Weekdays", true
	case "0,6", "6,0", "6,7", "7,6":
		return "Weekends", true
	}
	var names []string
	seen := map[int]bool{}
	for _, d := range strings.Split(dow, ",") {
		n, ok := number(d, 0, 7)
		if !ok {
			return "", false
		}
		n %= 7
		if seen[n] {
			return "", false
		}
		seen[n] = true
		names = append(names, dayNames[n])
	}
	return andList(names), true
}

// number is s as a plain number in lo..hi.
func number(s string, lo, hi int) (int, bool) {
	if s == "" || strings.TrimLeft(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, false
	}
	return n, true
}

// stepOf is n of a "*/n" field.
func stepOf(s string) (int, bool) {
	rest, ok := strings.CutPrefix(s, "*/")
	if !ok {
		return 0, false
	}
	return number(rest, 1, 60)
}

func clock(h, m int) string {
	return twoDigits(h) + ":" + twoDigits(m)
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func ordinal(n int) string {
	suffix := "th"
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		suffix = "st"
	case n%10 == 2:
		suffix = "nd"
	case n%10 == 3:
		suffix = "rd"
	}
	return strconv.Itoa(n) + suffix
}

// andList is "a", "a and b", "a, b and c".
func andList(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
