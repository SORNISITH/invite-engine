package inviteengine

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

const maxDesks = 500

// Ceremony [Public]: one ceremony of the program: "# Evening | ពេលល្ងាច | Garden Hall | 2027-01-30".
type Ceremony struct {
	Name       string // the first name that is written, guests are saved with it
	En, Km     string
	Place, Day string
	Lines      []string // with the heading
}

// Ceremonies [Public]: splits a program at its headings; before = lines for everybody.
func Ceremonies(program string) (before []string, parts []Ceremony) {
	for text := range strings.SplitSeq(program, "\n") {
		heading, ok := strings.CutPrefix(strings.TrimSpace(text), "#")
		if ok {
			f := append(strings.Split(heading, "|"), "", "", "")
			for i := range f {
				f[i] = strings.TrimSpace(f[i])
			}
			if name := cmp.Or(f[0], f[1]); name != "" {
				parts = append(parts, Ceremony{Name: name, En: f[0], Km: f[1], Place: f[2], Day: f[3]})
			}
		}
		if len(parts) == 0 {
			before = append(before, text)
		} else {
			parts[len(parts)-1].Lines = append(parts[len(parts)-1].Lines, text)
		}
	}
	return before, parts
}

// Line [Public]: one line of the program; Heading = a ceremony.
type Line struct {
	Heading bool   `json:"heading,omitempty"`
	Time    string `json:"time,omitempty"`
	Text    string `json:"text"`
	TextKm  string `json:"text_km"`
	Place   string `json:"place,omitempty"`
	Day     string `json:"day,omitempty"`
}

// Lines [Public]: reads a program: "# name | name in Khmer | place | day" and "time | text | text in Khmer".
func Lines(program string) []Line {
	lines := []Line{}
	for text := range strings.SplitSeq(program, "\n") {
		heading, ok := strings.CutPrefix(strings.TrimSpace(text), "#")
		if heading == "" {
			continue
		}
		f := append(strings.Split(heading, "|"), "", "", "")
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		if ok {
			lines = append(lines, Line{Heading: true, Text: f[0], TextKm: f[1], Place: f[2], Day: f[3]})
		} else {
			lines = append(lines, Line{Time: f[0], Text: f[1], TextKm: f[2]})
		}
	}
	return lines
}

// Parts [Public]: the names of the ceremonies, nil when there is nothing to choose.
func Parts(program string) []string {
	_, parts := Ceremonies(program)
	var names []string
	for _, p := range parts {
		if !slices.Contains(names, p.Name) {
			names = append(names, p.Name)
		}
	}
	if len(names) < 2 {
		return nil
	}
	return names
}

// invitedTo [Private]: reports if a guest is invited to a ceremony, "" = all.
func invitedTo(chosen, name string) bool {
	return chosen == "" || slices.Contains(strings.Split(chosen, "\n"), name)
}

// Only [Public]: the event as a guest of some ceremonies may see it, without a trace of the others.
func Only(e Event, chosen string) Event {
	if chosen == "" {
		return e
	}
	before, parts := Ceremonies(e.Program)
	parts = slices.DeleteFunc(parts, func(p Ceremony) bool { return !invitedTo(chosen, p.Name) })
	program := before
	for _, p := range parts {
		program = append(program, p.Lines...)
	}
	e.Program, e.Clock = strings.Join(program, "\n"), ""
	if len(parts) == 0 {
		return e
	}
	first := parts[0]
	if first.Day != "" {
		e.Day = first.Day
	}
	if first.Place != "" {
		e.Place, e.PlaceKm, e.Map = first.Place, "", ""
	}
	for _, text := range first.Lines[1:] {
		clock, _, _ := strings.Cut(text, "|")
		if _, err := time.Parse("15:04", strings.TrimSpace(clock)); err == nil {
			e.Clock = strings.TrimSpace(clock)
			break
		}
	}
	return e
}

// checkParts [Private]: checks the headings of a program.
func checkParts(program string) error {
	_, parts := Ceremonies(program)
	if len(parts) > 10 {
		return bad("program: 10 ceremonies at most")
	}
	for _, p := range parts {
		if _, err := time.Parse(time.DateOnly, p.Day); p.Day != "" && err != nil {
			return bad("program: write a ceremony like: # Evening | ពេលល្ងាច | place | 2027-01-30")
		}
		if len([]rune(p.Name)) > 90 {
			return bad("program: the name of a ceremony has 90 letters at most")
		}
	}
	return nil
}

// MoveParts [Public]: finds the ceremonies of a guest in a changed program, false when one is gone.
func MoveParts(chosen string, old, now []string) (string, bool) {
	if chosen == "" {
		return "", true
	}
	names := strings.Split(chosen, "\n")
	for i, name := range names {
		if slices.Contains(now, name) {
			continue
		}
		at := slices.Index(old, name)
		if at < 0 || len(old) != len(now) || slices.Contains(old, now[at]) {
			return "", false
		}
		names[i] = now[at] // a new name at the same place
	}
	return strings.Join(names, "\n"), true
}

// pickParts [Private]: checks the ceremonies of a guest and puts them in order, none or all = "".
func pickParts(chosen string, all []string) (string, error) {
	if strings.TrimSpace(chosen) == "" {
		return "", nil
	}
	names := strings.Split(chosen, "\n")
	for _, name := range names {
		if !slices.Contains(all, name) {
			return "", bad("parts: %q is not in the program", name)
		}
	}
	picked := slices.DeleteFunc(slices.Clone(all), func(name string) bool { return !slices.Contains(names, name) })
	if len(picked) == len(all) {
		return "", nil
	}
	return strings.Join(picked, "\n"), nil
}

// Coming [Public]: people who need a chair, everybody who has not said no.
func (g Guest) Coming() int64 {
	switch g.Answer {
	case "yes":
		return g.People
	case "no":
		return 0
	}
	return g.Seats
}

// FillDesks [Public]: gives a table to guests without one, a group stays together when it fits.
func FillDesks(guests []Guest, size int64) {
	used, teams, last := map[int64]int64{}, map[string]map[int64]bool{}, int64(0)
	sit := func(g *Guest, desk int64) {
		g.Desk = desk
		used[desk] += g.Coming()
		last = max(last, desk)
		if teams[g.Team] == nil {
			teams[g.Team] = map[int64]bool{}
		}
		teams[g.Team][desk] = true
	}
	open := map[string]int64{}
	for i := range guests {
		if g := &guests[i]; g.Desk > 0 && g.Coming() > 0 {
			sit(g, g.Desk)
		} else {
			open[g.Team] += g.Coming()
		}
	}
	find := func(need int64, ok func(desk int64) bool) int64 {
		for desk := int64(1); desk <= last; desk++ {
			if used[desk]+need <= size && ok(desk) {
				return desk
			}
		}
		return 0
	}
	for i := range guests {
		g := &guests[i]
		if g.Desk > 0 || g.Coming() == 0 {
			continue
		}
		desk := int64(0)
		if g.Team != "" {
			desk = find(g.Coming(), func(desk int64) bool { return teams[g.Team][desk] })
		}
		if desk == 0 {
			desk = find(min(max(open[g.Team], g.Coming()), size), func(int64) bool { return true })
		}
		if desk == 0 && g.Team == "" {
			desk = find(g.Coming(), func(int64) bool { return true })
		}
		if desk == 0 {
			desk = min(last+1, maxDesks)
		}
		open[g.Team] -= g.Coming()
		sit(g, desk)
	}
}
