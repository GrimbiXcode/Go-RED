package oncall

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type list = []any
type item = map[string]any

func people(names ...string) list {
	out := list{}
	for _, n := range names {
		out = append(out, item{"name": n, "email": n + "@example.org"})
	}
	return out
}

func schedule(t *testing.T, config item) func(string) string {
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	zone, err := time.LoadLocation("Europe/Zurich")
	require.NoError(t, err)
	return func(at string) string {
		when, err := time.ParseInLocation("2006-01-02 15:04", at, zone)
		require.NoError(t, err)
		p, _ := n.OnCall(when)
		return p.Name
	}
}

func TestTurns(t *testing.T) {
	at := schedule(t, item{"people": people("ada", "bob", "cy"), "start": "2027-01-04", "change": "08:00"})
	assert.Equal(t, "cy", at("2027-01-04 07:59"))
	assert.Equal(t, "ada", at("2027-01-04 08:00"))
	assert.Equal(t, "ada", at("2027-01-11 07:59"))
	assert.Equal(t, "bob", at("2027-01-11 08:00"))
	assert.Equal(t, "ada", at("2027-01-25 08:00"))
	assert.Equal(t, "bob", at("2026-12-27 12:00"), "also before the first day")
	// The clocks change on 28 March: the turn still changes at eight.
	assert.Equal(t, "cy", at("2027-03-29 07:59"))
	assert.Equal(t, "ada", at("2027-03-29 08:00"))

	at = schedule(t, item{"people": people("ada", "bob"), "turn": "day", "start": "2027-01-04", "change": "00:00"})
	assert.Equal(t, "ada", at("2027-01-04 00:00"))
	assert.Equal(t, "bob", at("2027-01-05 23:59"))

	// Without a first day a week begins on Monday.
	at = schedule(t, item{"people": people("ada", "bob")})
	assert.NotEqual(t, at("2027-01-04 07:59"), at("2027-01-04 08:00"))
	assert.Equal(t, at("2027-01-04 08:00"), at("2027-01-11 07:59"))
}

func TestPlan(t *testing.T) {
	at := schedule(t, item{"people": people("early", "night", "weekend"), "mode": "plan", "plan": list{
		item{"person": "early", "days": "1-5", "from": "06:00", "to": "22:00"},
		item{"person": "night", "days": "1-5", "from": "22:00", "to": "06:00"},
		item{"person": "weekend", "days": "0,6", "from": "08:00", "to": "08:00"},
	}})
	assert.Equal(t, "weekend", at("2027-01-04 05:59"), "the last weekend's Sunday")
	assert.Equal(t, "early", at("2027-01-04 06:00"))
	assert.Equal(t, "early", at("2027-01-04 21:59"))
	assert.Equal(t, "night", at("2027-01-04 22:00"))
	assert.Equal(t, "night", at("2027-01-09 05:59"), "begins on Friday and ends on Saturday")
	assert.Equal(t, "", at("2027-01-09 06:00"))
	assert.Equal(t, "weekend", at("2027-01-09 08:00"))
	assert.Equal(t, "weekend", at("2027-01-11 05:00"), "a whole day from Sunday at eight")
}

func TestExceptions(t *testing.T) {
	at := schedule(t, item{"people": people("ada", "bob", "cy"), "start": "2027-01-04", "change": "08:00", "exceptions": list{
		item{"person": "cy", "from": "2027-01-05", "to": "2027-01-06"},
		item{"person": "bob", "from": "2027-01-06 12:00", "to": "2027-01-06 13:00"},
	}})
	assert.Equal(t, "ada", at("2027-01-04 23:59"))
	assert.Equal(t, "cy", at("2027-01-05 00:00"))
	assert.Equal(t, "bob", at("2027-01-06 12:30"))
	assert.Equal(t, "cy", at("2027-01-06 23:59"))
	assert.Equal(t, "ada", at("2027-01-07 00:00"))
}

func TestMistakes(t *testing.T) {
	for want, config := range map[string]item{
		"a person is required":           {},
		"has no name":                    {"people": list{item{"email": "x"}}},
		"twice":                          {"people": people("ada", "ada")},
		"unknown mode":                   {"people": people("ada"), "mode": "x"},
		"unknown length":                 {"people": people("ada"), "turn": "year"},
		"must look like":                 {"people": people("ada"), "start": "4.1.2027"},
		"not a time":                     {"people": people("ada"), "change": "8 Uhr"},
		"plan is empty":                  {"people": people("ada"), "mode": "plan"},
		`"bob" is not in the list`:       {"people": people("ada"), "mode": "plan", "plan": list{item{"person": "bob"}}},
		"not weekdays":                   {"people": people("ada"), "mode": "plan", "plan": list{item{"person": "ada", "days": "Mo"}}},
		"exception 1: \"\" is not a day": {"people": people("ada"), "exceptions": list{item{"person": "ada"}}},
		"exception 1 ends before":        {"people": people("ada"), "exceptions": list{item{"person": "ada", "from": "2027-01-05", "to": "2027-01-04"}}},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), want)
	}
}
