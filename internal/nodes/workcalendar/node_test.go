package workcalendar

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type (
	list = []any
	obj  = map[string]any
)

func calendar(t *testing.T, config obj) (*Node, func(string) time.Time) {
	t.Helper()
	n := &Node{}
	config["zone"] = "Europe/Zurich"
	require.NoError(t, n.SetConfig(config))
	return n, func(s string) time.Time {
		at, err := time.ParseInLocation("2006-01-02 15:04", s, n.zone)
		require.NoError(t, err)
		return at.UTC() // any zone will do
	}
}

func TestEaster(t *testing.T) {
	for year, want := range map[int]string{2000: "04-23", 2008: "03-23", 2024: "03-31", 2027: "03-28", 2038: "04-25"} {
		m, d := easterSunday(year)
		assert.Equal(t, want, date(year, m, d).Format("01-02"), "%d", year)
	}
}

func TestHolidays(t *testing.T) {
	n, at := calendar(t, obj{"holidays": list{
		obj{"name": "Christmas", "day": "12-25"}, obj{"name": "Good Friday", "day": "easter-2"}, obj{"name": "Ascension", "day": "easter + 39"},
		obj{"name": "Shutdown", "day": "2027-07-26", "until": "2027-08-06"}, obj{"name": "Leap", "day": "02-29"}, obj{"name": "Once", "day": "2027-10-04"},
	}})
	for day, want := range map[string]string{
		"2027-12-25": "Christmas", "2030-12-25": "Christmas", "2027-03-26": "Good Friday", "2027-05-06": "Ascension",
		"2027-07-25": "", "2027-07-26": "Shutdown", "2027-08-06": "Shutdown", "2027-08-07": "", "2028-07-26": "",
		"2028-02-29": "Leap", "2027-03-01": "", "2027-10-04": "Once", "2028-10-04": "",
	} {
		for _, clock := range []string{" 00:00", " 23:59"} {
			got, ok := n.Holiday(at(day + clock))
			assert.Equal(t, want, got, day)
			assert.Equal(t, want != "", ok, day)
		}
	}
	assert.False(t, n.Workday(at("2027-10-04 12:00")))
	assert.True(t, n.Workday(at("2027-10-05 12:00")))
	assert.False(t, n.Workday(at("2027-10-09 12:00")), "a Saturday")
}

func threeShifts() obj {
	return obj{
		"holidays": list{obj{"name": "Labour Day", "day": "05-01"}, obj{"name": "x", "day": "2027-01-06"}},
		"shifts": list{
			obj{"name": "early", "from": "06:00", "to": "14:00"}, obj{"name": "late", "from": "14:00", "to": "22:00"},
			obj{"name": "night", "from": "22:00", "to": "06:00", "days": "0-4"},
			obj{"name": "guard", "days": "6", "from": "08:00", "to": "08:00", "holidays": true},
		},
		"extra": list{obj{"name": "extra", "from": "2027-01-09 06:00", "to": "2027-01-09 12:00"}},
	}
}

func TestShiftAt(t *testing.T) {
	n, at := calendar(t, threeShifts())
	for when, want := range map[string]string{
		"2027-01-04 05:59": "night", "2027-01-04 06:00": "early", "2027-01-04 14:00": "late", "2027-01-04 22:00": "night",
		"2027-01-06 05:59": "night", "2027-01-06 06:00": "", "2027-01-06 23:00": "", "2027-01-07 05:00": "", "2027-01-07 06:00": "early",
		"2027-01-08 23:00": "", "2027-01-09 07:00": "extra", "2027-01-09 12:00": "guard", "2027-01-10 07:59": "guard", "2027-01-10 08:00": "",
		"2027-05-01 09:00": "guard",
	} {
		s, ok := n.ShiftAt(at(when))
		assert.Equal(t, want, s.Name, when)
		assert.Equal(t, want != "", ok, when)
	}
	s, _ := n.ShiftAt(at("2027-01-05 03:00"))
	assert.Equal(t, obj{"name": "night", "start": float64(at("2027-01-04 22:00").UnixMilli()), "end": float64(at("2027-01-05 06:00").UnixMilli()), "day": "2027-01-04"}, s.Map())

	// The clocks go forward: the night is an hour shorter.
	s, _ = n.ShiftAt(at("2027-03-29 01:00"))
	assert.Equal(t, 8*time.Hour, s.End.Sub(s.Start))
	n, at = calendar(t, obj{"shifts": list{obj{"name": "night", "from": "22:00", "to": "06:00", "days": "*"}}})
	s, _ = n.ShiftAt(at("2027-03-28 05:00"))
	assert.Equal(t, 7*time.Hour, s.End.Sub(s.Start))
}

func TestNextShift(t *testing.T) {
	n, at := calendar(t, threeShifts())
	next := func(from string, ends bool, name string) string {
		s, ok := n.NextShift(at(from), ends, name)
		if !ok {
			return ""
		}
		when := s.Start
		if ends {
			when = s.End
		}
		return s.Name + " " + when.Format("2006-01-02 15:04")
	}
	assert.Equal(t, "early 2027-01-04 06:00", next("2027-01-04 05:59", false, ""))
	assert.Equal(t, "late 2027-01-04 14:00", next("2027-01-04 06:00", false, ""), "strictly later")
	assert.Equal(t, "early 2027-01-07 06:00", next("2027-01-05 22:00", false, ""), "over the holiday")
	assert.Equal(t, "night 2027-01-06 06:00", next("2027-01-05 22:00", true, ""))
	assert.Equal(t, "extra 2027-01-09 06:00", next("2027-01-08 22:00", false, ""))
	assert.Equal(t, "extra 2027-01-09 12:00", next("2027-01-09 06:00", true, ""))
	assert.Equal(t, "guard 2027-01-09 08:00", next("2027-01-04 05:59", false, "guard"))
	assert.Equal(t, "extra 2027-01-09 06:00", next("2027-01-04 05:59", false, "extra"))
	assert.Empty(t, next("2027-01-10 05:59", false, "extra"))
	assert.Empty(t, next("2027-01-10 05:59", false, "other"))
	assert.True(t, n.HasShift("extra"))
	assert.True(t, n.HasShift("night"))
	assert.False(t, n.HasShift("other"))
}

func TestFind(t *testing.T) {
	n, _ := calendar(t, obj{})
	rt := nodetest.Nodes(map[string]registry.Node{"c": n, "x": struct{ registry.Node }{}})
	found, err := Find(rt, "c")
	require.NoError(t, err)
	assert.Equal(t, "Europe/Zurich", found.Location().String())
	_, err = Find(rt, "x")
	assert.ErrorContains(t, err, "not a work calendar")
	_, err = Find(rt, "y")
	assert.ErrorContains(t, err, "does not exist")
}

func TestMistakes(t *testing.T) {
	holiday := func(day, until string) obj { return obj{"holidays": list{obj{"day": day, "until": until}}} }
	shift := func(o obj) obj { return obj{"shifts": list{o}} }
	for want, config := range map[string]obj{
		"not a time zone":                    {"zone": "Zürich"},
		"days of work":                       {"workdays": "Mo"},
		"holiday 1: \"x\" is not a day":      holiday("x", ""),
		"not a day of the year":              holiday("13-01", ""),
		"only a day with a year":             holiday("12-24", "2027-12-26"),
		"not a day like 2027-12-24":          holiday("2027-12-24", "12-26"),
		"holiday 1: it ends":                 holiday("2027-12-24", "2027-12-23"),
		"shift 1: it has no name":            shift(obj{}),
		"shift 1: \"25:00\" is not a time":   shift(obj{"name": "a", "from": "25:00"}),
		"shift 1: \"x\" are not weekdays":    shift(obj{"name": "a", "days": "x"}),
		"extra shift 1: \"\" is not a time":  {"extra": list{obj{"name": "a"}}},
		"extra shift 1: it ends before":      {"extra": list{obj{"name": "a", "from": "2027-01-09 06:00", "to": "2027-01-09 06:00"}}},
		"extra shift 1: \"6\" is not a time": {"extra": list{obj{"name": "a", "from": "2027-01-09 06:00", "to": "6"}}},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), want)
	}
}
