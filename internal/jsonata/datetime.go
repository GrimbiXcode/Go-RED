package jsonata

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// This file ports the reference's datetime.js: $formatInteger,
// $parseInteger, $fromMillis/$now (format-dateTime pictures) and
// $toMillis (parsing with pictures). Dates are computed like JavaScript's
// Date in UTC, including NaN for invalid dates.

var few = []string{"Zero", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten",
	"Eleven", "Twelve", "Thirteen", "Fourteen", "Fifteen", "Sixteen", "Seventeen", "Eighteen", "Nineteen"}
var ordinals = []string{"Zeroth", "First", "Second", "Third", "Fourth", "Fifth", "Sixth", "Seventh", "Eighth", "Ninth", "Tenth",
	"Eleventh", "Twelfth", "Thirteenth", "Fourteenth", "Fifteenth", "Sixteenth", "Seventeenth", "Eighteenth", "Nineteenth"}
var decades = []string{"Twenty", "Thirty", "Forty", "Fifty", "Sixty", "Seventy", "Eighty", "Ninety", "Hundred"}
var magnitudes = []string{"Thousand", "Million", "Billion", "Trillion"}

func numberToWords(value float64, ordinal bool) string {
	if math.IsNaN(value) {
		return ""
	}
	var lookup func(num float64, prev, ord bool) string
	lookup = func(num float64, prev, ord bool) string {
		words := ""
		switch {
		case num <= 19:
			if prev {
				words = " and "
			}
			if ord {
				words += ordinals[int(num)]
			} else {
				words += few[int(num)]
			}
		case num < 100:
			tens := int(math.Floor(num / 10))
			rem := math.Mod(num, 10)
			if prev {
				words = " and "
			}
			words += decades[tens-2]
			if rem > 0 {
				words += "-" + lookup(rem, false, ord)
			} else if ord {
				words = words[:len(words)-1] + "ieth"
			}
		case num < 1000:
			hundreds := int(math.Floor(num / 100))
			rem := math.Mod(num, 100)
			if prev {
				words = ", "
			}
			words += few[hundreds] + " Hundred"
			if rem > 0 {
				words += lookup(rem, true, ord)
			} else if ord {
				words += "th"
			}
		default:
			mag := int(math.Floor(math.Log10(num) / 3))
			if mag > len(magnitudes) {
				mag = len(magnitudes)
			}
			factor := math.Pow(10, float64(mag*3))
			mant := math.Floor(num / factor)
			rem := num - mant*factor
			if prev {
				words = ", "
			}
			words += lookup(mant, false, false) + " " + magnitudes[mag-1]
			if rem > 0 {
				words += lookup(rem, true, ord)
			} else if ord {
				words += "th"
			}
		}
		return words
	}
	return lookup(value, false, ordinal)
}

var (
	wordValues     = map[string]float64{}
	wordsByInitial = map[byte][]string{}
)

func init() {
	var order []string
	add := func(k string, v float64) {
		if _, ok := wordValues[k]; !ok {
			order = append(order, k)
		}
		wordValues[k] = v
	}
	for i, w := range few {
		add(strings.ToLower(w), float64(i))
	}
	for i, w := range ordinals {
		add(strings.ToLower(w), float64(i))
	}
	for i, w := range decades {
		lw := strings.ToLower(w)
		add(lw, float64((i+2)*10))
		add(lw[:len(w)-1]+"ieth", float64((i+2)*10))
	}
	add("hundredth", 100)
	for i, w := range magnitudes {
		lw := strings.ToLower(w)
		val := math.Pow(10, float64((i+1)*3))
		add(lw, val)
		add(lw+"th", val)
	}
	for _, w := range append(order, "and") {
		up := strings.ToUpper(w)
		wordsByInitial[up[0]] = append(wordsByInitial[up[0]], up)
	}
}

var wordSplit = regexp.MustCompile(`,\s|\sand\s|[\s\\-]`)

func wordsToNumber(text string) float64 {
	parts := wordSplit.Split(text, -1)
	segs := []float64{0}
	for _, part := range parts {
		value, ok := wordValues[part]
		if !ok {
			value = math.NaN()
		}
		if value < 100 {
			top := segs[len(segs)-1]
			segs = segs[:len(segs)-1]
			if top >= 1000 {
				segs = append(segs, top)
				top = 0
			}
			segs = append(segs, top+value)
		} else {
			top := segs[len(segs)-1]
			segs[len(segs)-1] = top * value
		}
	}
	sum := 0.0
	for _, s := range segs {
		sum += s
	}
	return sum
}

var romanNumerals = []struct {
	v float64
	s string
}{{1000, "m"}, {900, "cm"}, {500, "d"}, {400, "cd"}, {100, "c"}, {90, "xc"}, {50, "l"}, {40, "xl"},
	{10, "x"}, {9, "ix"}, {5, "v"}, {4, "iv"}, {1, "i"}}

const maxRoman = 1e7

var romanValues = map[rune]float64{'M': 1000, 'D': 500, 'C': 100, 'L': 50, 'X': 10, 'V': 5, 'I': 1}

func decimalToRoman(value float64) string {
	var sb strings.Builder
	for _, n := range romanNumerals {
		count := math.Floor(value / n.v)
		if count > 0 {
			sb.WriteString(strings.Repeat(n.s, int(count)))
			value -= count * n.v
		}
	}
	return sb.String()
}

func romanToDecimal(roman string) float64 {
	decimal := 0.0
	max := 1.0
	r := []rune(roman)
	for i := len(r) - 1; i >= 0; i-- {
		value, ok := romanValues[r[i]]
		if !ok {
			value = math.NaN()
		}
		if value < max {
			decimal -= value
		} else {
			max = value
			decimal += value
		}
	}
	return decimal
}

func decimalToLetters(value float64, aChar rune) string {
	var letters []rune
	for value > 0 {
		letters = append([]rune{rune(math.Mod(value-1, 26)) + aChar}, letters...)
		value = math.Floor((value - 1) / 26)
	}
	return string(letters)
}

func lettersToDecimal(letters string, aChar rune) float64 {
	u := []rune(letters)
	decimal := 0.0
	for i := 0; i < len(u); i++ {
		decimal += float64(u[len(u)-i-1]-aChar+1) * math.Pow(26, float64(i))
	}
	return decimal
}

const (
	fmtDecimal  = "decimal"
	fmtLetters  = "letters"
	fmtRoman    = "roman"
	fmtWords    = "words"
	fmtSequence = "sequence"
	caseUpper   = "upper"
	caseLower   = "lower"
	caseTitle   = "title"
)

type groupingSep struct {
	position  int
	character string
}

type integerFormat struct {
	primary         string
	tcase           string
	ordinal         bool
	zeroCode        rune
	mandatoryDigits int
	optionalDigits  int
	regular         bool
	regularSep      groupingSep
	separators      []groupingSep
	token           string
	parseWidth      int
}

func fnFormatInteger(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	format, err := analyseIntegerPicture(str(arg(a, 1)))
	if err != nil {
		return nil, err
	}
	return formatIntegerSpec(math.Floor(num(v)), format)
}

func formatIntegerSpec(value float64, format *integerFormat) (string, error) {
	var out string
	negative := value < 0
	value = math.Abs(value)
	switch format.primary {
	case fmtLetters:
		a := 'a'
		if format.tcase == caseUpper {
			a = 'A'
		}
		out = decimalToLetters(value, a)
	case fmtRoman:
		if value > maxRoman {
			out = decimalDigitsToString(decimalDigits(value), 0)
		} else {
			out = decimalToRoman(value)
			if format.tcase == caseUpper {
				out = strings.ToUpper(out)
			}
		}
	case fmtWords:
		out = numberToWords(value, format.ordinal)
		if format.tcase == caseUpper {
			out = strings.ToUpper(out)
		} else if format.tcase == caseLower {
			out = strings.ToLower(out)
		}
	case fmtDecimal:
		out = decimalDigitsToString(decimalDigits(value), 0)
		if pad := format.mandatoryDigits - utf8.RuneCountInString(out); pad > 0 {
			out = strings.Repeat("0", pad) + out
		}
		if format.zeroCode != 0x30 {
			r := []rune(out)
			for i, ch := range r {
				r[i] = ch + format.zeroCode - 0x30
			}
			out = string(r)
		}
		r := []rune(out)
		if format.regular {
			n := (len(r) - 1) / format.regularSep.position
			for ii := n; ii > 0; ii-- {
				pos := len(r) - ii*format.regularSep.position
				r = insertRunes(r, pos, []rune(format.regularSep.character))
			}
		} else {
			for i := len(format.separators) - 1; i >= 0; i-- {
				sep := format.separators[i]
				pos := len(r) - sep.position
				r = insertRunes(r, pos, []rune(sep.character))
			}
		}
		out = string(r)
		if format.ordinal {
			suffix := ""
			if len(r) > 0 {
				switch r[len(r)-1] {
				case '1':
					suffix = "st"
				case '2':
					suffix = "nd"
				case '3':
					suffix = "rd"
				}
			}
			if suffix == "" || (len(r) > 1 && r[len(r)-2] == '1') {
				suffix = "th"
			}
			out += suffix
		}
	case fmtSequence:
		return "", errValue("D3130", format.token)
	}
	if negative {
		out = "-" + out
	}
	return out, nil
}

func insertRunes(r []rune, pos int, ins []rune) []rune {
	if pos < 0 {
		pos = 0
	}
	if pos > len(r) {
		pos = len(r)
	}
	out := append([]rune{}, r[:pos]...)
	out = append(out, ins...)
	return append(out, r[pos:]...)
}

var decimalGroups = []rune{0x30, 0x0660, 0x06F0, 0x07C0, 0x0966, 0x09E6, 0x0A66, 0x0AE6, 0x0B66, 0x0BE6, 0x0C66, 0x0CE6,
	0x0D66, 0x0DE6, 0x0E50, 0x0ED0, 0x0F20, 0x1040, 0x1090, 0x17E0, 0x1810, 0x1946, 0x19D0, 0x1A80, 0x1A90, 0x1B50, 0x1BB0,
	0x1C40, 0x1C50, 0xA620, 0xA8D0, 0xA900, 0xA9D0, 0xA9F0, 0xAA50, 0xABF0, 0xFF10}

func analyseIntegerPicture(picture string) (*integerFormat, error) {
	format := &integerFormat{primary: fmtDecimal, tcase: caseLower}
	primary := picture
	if semi := strings.LastIndex(picture, ";"); semi != -1 {
		primary = picture[:semi]
		modifier := picture[semi+1:]
		if strings.HasPrefix(modifier, "o") {
			format.ordinal = true
		}
	}
	switch primary {
	case "A":
		format.tcase = caseUpper
		format.primary = fmtLetters
	case "a":
		format.primary = fmtLetters
	case "I":
		format.tcase = caseUpper
		format.primary = fmtRoman
	case "i":
		format.primary = fmtRoman
	case "W":
		format.tcase = caseUpper
		format.primary = fmtWords
	case "Ww":
		format.tcase = caseTitle
		format.primary = fmtWords
	case "w":
		format.primary = fmtWords
	default:
		zeroCode := rune(-1)
		mandatory, optional, sepPos := 0, 0, 0
		var seps []groupingSep
		cps := []rune(primary)
		for i := len(cps) - 1; i >= 0; i-- {
			cp := cps[i]
			digit := false
			for _, g := range decimalGroups {
				if cp >= g && cp <= g+9 {
					digit = true
					mandatory++
					sepPos++
					if zeroCode == -1 {
						zeroCode = g
					} else if g != zeroCode {
						return nil, &Error{Code: "D3131"}
					}
					break
				}
			}
			if !digit {
				if cp == '#' {
					sepPos++
					optional++
				} else {
					seps = append(seps, groupingSep{position: sepPos, character: string(cp)})
				}
			}
		}
		if mandatory > 0 {
			format.primary = fmtDecimal
			format.zeroCode = zeroCode
			format.mandatoryDigits = mandatory
			format.optionalDigits = optional
			if reg := regularRepeat(seps); reg > 0 {
				format.regular = true
				format.regularSep = groupingSep{position: reg, character: seps[0].character}
			} else {
				format.separators = seps
			}
		} else {
			format.primary = fmtSequence
			format.token = primary
		}
	}
	return format, nil
}

func regularRepeat(seps []groupingSep) int {
	if len(seps) == 0 {
		return 0
	}
	for _, s := range seps[1:] {
		if s.character != seps[0].character {
			return 0
		}
	}
	gcd := func(a, b int) int {
		for b != 0 {
			a, b = b, a%b
		}
		return a
	}
	factor := seps[0].position
	positions := map[int]bool{}
	for _, s := range seps {
		positions[s.position] = true
	}
	for _, s := range seps[1:] {
		factor = gcd(factor, s.position)
	}
	for index := 1; index <= len(seps); index++ {
		if !positions[index*factor] {
			return 0
		}
	}
	return factor
}

// groupingSeparators returns the separators of a format as a list.
func (f *integerFormat) groupingSeparators() []groupingSep {
	if f.regular {
		return []groupingSep{f.regularSep}
	}
	return f.separators
}

var defaultPresentationModifiers = map[byte]string{
	'Y': "1", 'M': "1", 'D': "1", 'd': "1", 'F': "n", 'W': "1", 'w': "1", 'X': "1", 'x': "1", 'H': "1", 'h': "1",
	'P': "n", 'm': "01", 's': "01", 'f': "1", 'Z': "01:01", 'z': "01:01", 'C': "n", 'E': "n",
}

const (
	maxWidthModifier = 100
	maxMatchSize     = 1e6
)

// optNum is a number that may be undefined.
type optNum struct {
	v   float64
	set bool
}

type dtPart struct {
	literal       bool
	value         string
	component     byte
	hasWidth      bool
	widthMin      optNum
	widthMax      optNum
	presentation1 string
	presentation2 string
	ordinal       bool
	names         string
	intFormat     *integerFormat
	n             int
}

type dtSpec struct {
	parts []*dtPart
}

type fracFormat struct {
	picture  []rune
	format   *integerFormat
	min, max int
}

func fractionalSecondsFormat(p *dtPart) (*fracFormat, error) {
	picture := []rune(p.presentation1)
	format, err := analyseIntegerPicture(p.presentation1 + ";")
	if err != nil {
		return nil, err
	}
	minD := format.mandatoryDigits
	maxD := minD + format.optionalDigits
	if p.hasWidth {
		if p.widthMin.set {
			minD = int(math.Max(float64(minD), p.widthMin.v))
		}
		maxD = max(maxD, minD)
		if p.widthMax.set {
			maxD = int(math.Max(float64(maxD), p.widthMax.v))
		}
	} else if len(picture) == 1 {
		maxD = 3
	}
	return &fracFormat{picture: picture, format: format, min: minD, max: maxD}, nil
}

// jsParseInt is parseInt(s) (radix 10), NaN when there are no digits.
func jsParseInt(s string) float64 {
	n, ok := parseIntPrefixBig(s)
	if !ok {
		return math.NaN()
	}
	return n
}

func parseIntPrefixBig(s string) (float64, bool) {
	s = strings.TrimLeft(s, " \t\n\r\v\f")
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false
	}
	f, _ := strconv.ParseFloat(s[:i], 64)
	if neg {
		f = -f
	}
	return f, true
}

// analyseDateTimePicture analyses a picture; with maxLength >= 0 it
// returns nil when no timestamp of that length can match.
func analyseDateTimePicture(picture string, maxLength int) (*dtSpec, error) {
	spec := &dtSpec{}
	pic := []rune(picture)
	minLength := 0
	addLiteral := func(start, end int) {
		if end > start {
			lit := strings.ReplaceAll(string(pic[start:end]), "]]", "]")
			spec.parts = append(spec.parts, &dtPart{literal: true, value: lit})
			minLength += len16(lit)
		}
	}
	start, pos := 0, 0
	for pos < len(pic) {
		if pic[pos] == '[' {
			if pos+1 < len(pic) && pic[pos+1] == '[' {
				addLiteral(start, pos)
				spec.parts = append(spec.parts, &dtPart{literal: true, value: "["})
				minLength++
				pos += 2
				start = pos
				continue
			}
			addLiteral(start, pos)
			start = pos
			end := -1
			for i := start; i < len(pic); i++ {
				if pic[i] == ']' {
					end = i
					break
				}
			}
			if end == -1 {
				return nil, &Error{Code: "D3135"}
			}
			pos = end
			marker := removeWhitespace(string(pic[start+1 : pos]))
			d := &dtPart{}
			if marker != "" {
				d.component = marker[0]
			}
			var presMod string
			if comma := strings.LastIndex(marker, ","); comma != -1 {
				widthMod := marker[comma+1:]
				parseWidth := func(wm string, set bool) (optNum, error) {
					if !set || wm == "*" {
						return optNum{}, nil
					}
					w := jsParseInt(wm)
					if w > maxWidthModifier {
						return optNum{}, errValue("D3142", wm)
					}
					return optNum{v: w, set: true}, nil
				}
				var minS, maxS string
				maxSet := false
				if dash := strings.Index(widthMod, "-"); dash == -1 {
					minS = widthMod
				} else {
					minS = widthMod[:dash]
					maxS = widthMod[dash+1:]
					maxSet = true
				}
				var err error
				if d.widthMin, err = parseWidth(minS, true); err != nil {
					return nil, err
				}
				if d.widthMax, err = parseWidth(maxS, maxSet); err != nil {
					return nil, err
				}
				d.hasWidth = true
				presMod = marker[1:comma]
				if comma < 1 {
					presMod = ""
				}
			} else if len(marker) > 0 {
				presMod = marker[1:]
			}
			pm := []rune(presMod)
			hasPres := true
			if len(pm) == 1 {
				d.presentation1 = presMod
			} else if len(pm) > 1 {
				last := pm[len(pm)-1]
				if strings.ContainsRune("atco", last) {
					d.presentation2 = string(last)
					if last == 'o' {
						d.ordinal = true
					}
					d.presentation1 = string(pm[:len(pm)-1])
				} else {
					d.presentation1 = presMod
				}
			} else {
				d.presentation1, hasPres = defaultPresentationModifiers[d.component]
			}
			if !hasPres {
				return nil, errValue("D3132", string(rune(d.component)))
			}
			p1 := []rune(d.presentation1)
			if len(p1) > 0 && p1[0] == 'n' {
				d.names = caseLower
			} else if len(p1) > 0 && p1[0] == 'N' {
				if len(p1) > 1 && p1[1] == 'n' {
					d.names = caseTitle
				} else {
					d.names = caseUpper
				}
			} else if strings.IndexByte("YMDdFWwXxHhmsf", d.component) != -1 && d.component != 0 {
				pattern := d.presentation1
				if d.presentation2 != "" {
					pattern += ";" + d.presentation2
				}
				f, err := analyseIntegerPicture(pattern)
				if err != nil {
					return nil, err
				}
				d.intFormat = f
				if d.hasWidth && d.widthMin.set {
					if float64(f.mandatoryDigits) < d.widthMin.v {
						f.mandatoryDigits = int(d.widthMin.v)
					}
				}
				if d.component == 'Y' {
					d.n = -1
					if d.hasWidth && d.widthMax.set {
						d.n = int(d.widthMax.v)
						f.mandatoryDigits = d.n
					} else if w := f.mandatoryDigits + f.optionalDigits; w >= 2 {
						d.n = w
					}
				}
				if len(spec.parts) > 0 {
					prev := spec.parts[len(spec.parts)-1]
					if prev.intFormat != nil && (f.primary == fmtDecimal || d.component == 'f') {
						prev.intFormat.parseWidth = prev.intFormat.mandatoryDigits
					}
				}
			}
			if d.component == 'Z' || d.component == 'z' {
				f, err := analyseIntegerPicture(d.presentation1)
				if err != nil {
					return nil, err
				}
				d.intFormat = f
			}
			spec.parts = append(spec.parts, d)
			minLength++
			start = pos + 1
		}
		pos++
	}
	addLiteral(start, pos)
	if maxLength >= 0 && (minLength > maxLength || float64(len(spec.parts))*float64(maxLength+1) > maxMatchSize) {
		return nil, nil
	}
	return spec, nil
}

func removeWhitespace(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if !isJSSpace(r) {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func isJSSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

var dayNames = []string{"", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}
var monthNames = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September",
	"October", "November", "December"}

const millisInADay = 86400000.0

// dateUTC is JavaScript's Date.UTC.
func dateUTC(y, mo, d, h, mi, s, ms float64) float64 {
	for _, v := range []float64{y, mo, d, h, mi, s, ms} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return math.NaN()
		}
	}
	y, mo, d, h, mi, s, ms = math.Trunc(y), math.Trunc(mo), math.Trunc(d), math.Trunc(h), math.Trunc(mi), math.Trunc(s), math.Trunc(ms)
	if y >= 0 && y <= 99 {
		y += 1900
	}
	return timeClip(makeDate(makeDay(y, mo, d), h*3600000+mi*60000+s*1000+ms))
}

func makeDay(y, mo, d float64) float64 {
	ym := y + math.Floor(mo/12)
	mn := math.Mod(mo, 12)
	if mn < 0 {
		mn += 12
	}
	if math.Abs(ym) > 400000 {
		return math.NaN()
	}
	return float64(daysFromCivil(int64(ym), int64(mn)+1, 1)) + d - 1
}

func makeDate(day, t float64) float64 { return day*millisInADay + t }

func timeClip(t float64) float64 {
	if math.IsNaN(t) || math.Abs(t) > 8.64e15 {
		return math.NaN()
	}
	return math.Trunc(t) + 0
}

// daysFromCivil returns the days since 1970-01-01 of a proleptic
// Gregorian date.
func daysFromCivil(y, m, d int64) int64 {
	if m <= 2 {
		y--
	}
	era := y / 400
	if y < 0 && y%400 != 0 {
		era = (y - 399) / 400
	}
	yoe := y - era*400
	mp := (m + 9) % 12
	doy := (153*mp+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

func civilFromDays(z int64) (y, m, d int64) {
	z += 719468
	era := z / 146097
	if z < 0 && z%146097 != 0 {
		era = (z - 146096) / 146097
	}
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y = yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = doy - (153*mp+2)/5 + 1
	if mp < 10 {
		m = mp + 3
	} else {
		m = mp - 9
	}
	if m <= 2 {
		y++
	}
	return
}

// jsDate is a JavaScript Date in UTC (NaN for an invalid date).
type jsDate struct {
	t float64
}

func (d jsDate) valid() bool { return !math.IsNaN(d.t) }

func (d jsDate) fields() (y, mo, day, h, mi, s, ms, wd float64) {
	if !d.valid() {
		n := math.NaN()
		return n, n, n, n, n, n, n, n
	}
	days := math.Floor(d.t / millisInADay)
	rem := d.t - days*millisInADay
	yy, mm, dd := civilFromDays(int64(days))
	h = math.Floor(rem / 3600000)
	mi = math.Floor(math.Mod(rem, 3600000) / 60000)
	s = math.Floor(math.Mod(rem, 60000) / 1000)
	ms = math.Mod(rem, 1000)
	wd = math.Mod(days+4, 7)
	if wd < 0 {
		wd += 7
	}
	return float64(yy), float64(mm - 1), float64(dd), h, mi, s, ms, wd
}

type yearMonth struct{ year, month float64 }

func (ym yearMonth) nextMonth() yearMonth {
	if ym.month == 11 {
		return yearMonth{ym.year + 1, 0}
	}
	return yearMonth{ym.year, ym.month + 1}
}

func (ym yearMonth) previousMonth() yearMonth {
	if ym.month == 0 {
		return yearMonth{ym.year - 1, 11}
	}
	return yearMonth{ym.year, ym.month - 1}
}

func startOfFirstWeek(ym yearMonth) float64 {
	jan1 := dateUTC(ym.year, ym.month, 1, 0, 0, 0, 0)
	_, _, _, _, _, _, _, dow := jsDate{jan1}.fields()
	if dow == 0 {
		dow = 7
	}
	if dow > 4 {
		return jan1 + (8-dow)*millisInADay
	}
	return jan1 - (dow-1)*millisInADay
}

func deltaWeeks(start, end float64) float64 { return (end-start)/(millisInADay*7) + 1 }

// dateTimeFragment returns a component of a date: a number (NaN for an
// invalid date), a string (am/pm, ISO), or nil.
func dateTimeFragment(date jsDate, component byte) any {
	y, mo, d, h, mi, s, ms, wd := date.fields()
	switch component {
	case 'Y':
		return y
	case 'M':
		return mo + 1
	case 'D':
		return d
	case 'd':
		today := dateUTC(y, mo, d, 0, 0, 0, 0)
		firstJan := dateUTC(y, 0, 1, 0, 0, 0, 0)
		return (today-firstJan)/millisInADay + 1
	case 'F':
		if wd == 0 {
			return 7.0
		}
		return wd
	case 'W':
		thisYear := yearMonth{y, 0}
		startOfWeek1 := startOfFirstWeek(thisYear)
		today := dateUTC(thisYear.year, mo, d, 0, 0, 0, 0)
		week := deltaWeeks(startOfWeek1, today)
		if week > 52 {
			if today >= startOfFirstWeek(yearMonth{y + 1, 0}) {
				week = 1
			}
		} else if week < 1 {
			week = deltaWeeks(startOfFirstWeek(yearMonth{y - 1, 0}), today)
		}
		return math.Floor(week)
	case 'w':
		thisMonth := yearMonth{y, mo}
		startOfWeek1 := startOfFirstWeek(thisMonth)
		today := dateUTC(thisMonth.year, thisMonth.month, d, 0, 0, 0, 0)
		week := deltaWeeks(startOfWeek1, today)
		if week > 4 {
			if today >= startOfFirstWeek(thisMonth.nextMonth()) {
				week = 1
			}
		} else if week < 1 {
			week = deltaWeeks(startOfFirstWeek(thisMonth.previousMonth()), today)
		}
		return math.Floor(week)
	case 'X':
		thisYear := yearMonth{y, 0}
		startISO := startOfFirstWeek(thisYear)
		endISO := startOfFirstWeek(yearMonth{y + 1, 0})
		now := date.t
		switch {
		case !date.valid():
			return math.NaN()
		case now < startISO:
			return y - 1
		case now >= endISO:
			return y + 1
		}
		return y
	case 'x':
		thisMonth := yearMonth{y, mo}
		startISO := startOfFirstWeek(thisMonth)
		next := thisMonth.nextMonth()
		endISO := startOfFirstWeek(next)
		now := date.t
		switch {
		case !date.valid():
			return math.NaN()
		case now < startISO:
			return thisMonth.previousMonth().month + 1
		case now >= endISO:
			return next.month + 1
		}
		return thisMonth.month + 1
	case 'H':
		return h
	case 'h':
		v := math.Mod(h, 12)
		if v == 0 {
			return 12.0
		}
		return v
	case 'P':
		if h >= 12 {
			return "pm"
		}
		return "am"
	case 'm':
		return mi
	case 's':
		return s
	case 'f':
		return ms
	case 'C', 'E':
		return "ISO"
	}
	return nil
}

var (
	isoSpecOnce sync.Once
	isoSpec     *dtSpec
)

func formatDateTime(millis float64, picture string, hasPicture bool, timezone string, hasTimezone bool) (string, error) {
	offsetHours, offsetMinutes := 0.0, 0.0
	if hasTimezone {
		offset := jsParseInt(timezone)
		offsetMinutes = math.Mod(offset, 100)
		offsetHours = (offset - offsetMinutes) / 100
	}
	var spec *dtSpec
	if !hasPicture {
		isoSpecOnce.Do(func() {
			isoSpec, _ = analyseDateTimePicture("[Y0001]-[M01]-[D01]T[H01]:[m01]:[s01].[f001][Z01:01t]", -1)
		})
		spec = isoSpec
	} else {
		var err error
		if spec, err = analyseDateTimePicture(picture, -1); err != nil {
			return "", err
		}
	}
	offsetMillis := (60*offsetHours + offsetMinutes) * 60 * 1000
	date := jsDate{timeClip(millis + offsetMillis)}
	var sb strings.Builder
	for _, p := range spec.parts {
		if p.literal {
			sb.WriteString(p.value)
			continue
		}
		s, err := formatComponent(date, p, offsetHours, offsetMinutes)
		if err != nil {
			return "", err
		}
		sb.WriteString(s)
	}
	return sb.String(), nil
}

func formatComponent(date jsDate, p *dtPart, offsetHours, offsetMinutes float64) (string, error) {
	value := dateTimeFragment(date, p.component)
	switch {
	case strings.IndexByte("YMDdFWwXxHhms", p.component) != -1:
		v, _ := value.(float64)
		if p.component == 'Y' && p.n != -1 {
			v = math.Mod(v, math.Pow(10, float64(p.n)))
		}
		if p.names != "" {
			var name string
			found := false
			switch p.component {
			case 'M', 'x':
				if i := v - 1; i >= 0 && i < 12 && i == math.Trunc(i) {
					name, found = monthNames[int(i)], true
				}
			case 'F':
				if v >= 0 && v < 8 && v == math.Trunc(v) {
					name, found = dayNames[int(v)], true
				}
			default:
				return "", errValue("D3133", string(rune(p.component)))
			}
			if !found {
				name = ""
			}
			switch p.names {
			case caseUpper:
				name = strings.ToUpper(name)
			case caseLower:
				name = strings.ToLower(name)
			}
			if p.hasWidth && p.widthMax.set && float64(len16(name)) > p.widthMax.v {
				name = substr16(name, 0, int(p.widthMax.v))
			}
			return name, nil
		}
		return formatIntegerSpec(v, p.intFormat)
	case p.component == 'f':
		if p.names != "" {
			return "", errValue("D3133", "f")
		}
		v, _ := value.(float64)
		if p.intFormat.primary != fmtDecimal || math.IsNaN(v) {
			return formatIntegerSpec(v, p.intFormat)
		}
		ff, err := fractionalSecondsFormat(p)
		if err != nil {
			return "", err
		}
		s := "00" + numberToString(v)
		fraction := strings.TrimRight(s[len(s)-3:], "0")
		if len(fraction) < ff.min {
			fraction += strings.Repeat("0", ff.min-len(fraction))
		}
		if len(fraction) > ff.max {
			fraction = fraction[:ff.max]
		}
		digits := make([]string, len(fraction))
		for i, ch := range fraction {
			digits[i] = string(ff.format.zeroCode + (ch - '0'))
		}
		position := 0
		for _, ch := range ff.picture {
			if ch == '#' || (ch >= ff.format.zeroCode && ch <= ff.format.zeroCode+9) {
				position++
			} else if position < len(digits) {
				digits[position] = string(ch) + digits[position]
			}
		}
		return strings.Join(digits, ""), nil
	case p.component == 'Z' || p.component == 'z':
		offset := offsetHours*100 + offsetMinutes
		var s string
		var err error
		if p.intFormat.regular {
			s, err = formatIntegerSpec(math.Abs(offset), p.intFormat)
		} else {
			switch nd := p.intFormat.mandatoryDigits; {
			case nd == 1 || nd == 2:
				s, err = formatIntegerSpec(math.Abs(offsetHours), p.intFormat)
				if err == nil && offsetMinutes != 0 {
					f, _ := analyseIntegerPicture("00")
					m, _ := formatIntegerSpec(math.Floor(math.Abs(offsetMinutes)), f)
					s += ":" + m
				}
			case nd == 3 || nd == 4:
				s, err = formatIntegerSpec(math.Abs(offset), p.intFormat)
			default:
				return "", errValue("D3134", float64(nd))
			}
		}
		if err != nil {
			return "", err
		}
		if offset < 0 {
			s = "-" + s
		} else {
			s = "+" + s
		}
		if p.component == 'z' {
			s = "GMT" + s
		}
		if offset == 0 && p.presentation2 == "t" {
			s = "Z"
		}
		return s, nil
	case p.component == 'P':
		s, _ := value.(string)
		if p.names == caseUpper {
			s = strings.ToUpper(s)
		}
		return s, nil
	}
	if value == nil {
		return "undefined", nil
	}
	return jsToString(value), nil
}

func fnFromMillis(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	pic, hasPic := arg(a, 1).(string)
	tz, hasTz := arg(a, 2).(string)
	return formatDateTime(num(v), pic, hasPic, tz, hasTz)
}

func fnNow(c *call, a []any) (any, error) {
	pic, hasPic := arg(a, 0).(string)
	tz, hasTz := arg(a, 1).(string)
	return formatDateTime(float64(c.ev.timestamp.UnixMilli()), pic, hasPic, tz, hasTz)
}

// Parsing.

const (
	digitChars  = "0123456789"
	letterChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	romanChars  = "MDCLXVI"
	wordSeps    = "-, "
)

var ordinalSuffixes = []string{"TH", "ST", "ND", "RD"}

type matchPart struct {
	literal    *string
	literalLen int
	component  byte
	words      bool
	chars      string
	prefix     []string
	separator  string
	minutes    bool
	width      float64
	hasWidth   bool
	ordinal    bool
	parse      func(string) any
	isTimezone bool
}

func generateIntegerMatcher(f *integerFormat) (*matchPart, error) {
	m := &matchPart{}
	upper := f.tcase == caseUpper
	switch f.primary {
	case fmtLetters:
		m.chars = letterChars
		m.parse = func(v string) any {
			a := 'a'
			if upper {
				a = 'A'
			}
			return lettersToDecimal(v, a)
		}
	case fmtRoman:
		m.chars = romanChars
		m.parse = func(v string) any {
			if !upper {
				v = strings.ToUpper(v)
			}
			return romanToDecimal(v)
		}
	case fmtWords:
		m.words = true
		m.parse = func(v string) any { return wordsToNumber(strings.ToLower(v)) }
	case fmtDecimal:
		m.chars = digitChars
		if f.parseWidth != 0 {
			m.width, m.hasWidth = float64(f.parseWidth), true
		}
		m.ordinal = f.ordinal
		m.parse = func(v string) any {
			digits := v
			if f.ordinal {
				r := []rune(v)
				if len(r) >= 2 {
					digits = string(r[:len(r)-2])
				} else {
					digits = ""
				}
			}
			digits = removeGroupingSeparators(digits, f)
			if f.zeroCode != 0x30 {
				r := []rune(digits)
				for i, ch := range r {
					if ch >= f.zeroCode && ch <= f.zeroCode+9 {
						r[i] = ch - f.zeroCode + '0'
					}
				}
				digits = string(r)
			}
			return jsParseInt(digits)
		}
	case fmtSequence:
		return nil, errValue("D3130", f.token)
	}
	return m, nil
}

func removeGroupingSeparators(digits string, f *integerFormat) string {
	seps := f.groupingSeparators()
	if len(seps) == 0 {
		return digits
	}
	set := make(map[string]bool, 4)
	for _, sep := range seps {
		set[sep.character] = true
	}
	var sb strings.Builder
	for _, r := range digits {
		if !set[string(r)] {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func generateDateTimeMatcher(spec *dtSpec) ([]*matchPart, error) {
	var parts []*matchPart
	for _, part := range spec.parts {
		var res *matchPart
		switch {
		case part.literal:
			lit := canonicalize(part.value)
			res = &matchPart{literal: &lit, literalLen: utf8.RuneCountInString(lit)}
		case part.component == 'Z' || part.component == 'z':
			p := part
			res = &matchPart{isTimezone: true, chars: digitChars}
			var sep *groupingSep
			if p.intFormat.regular {
				s := p.intFormat.regularSep
				sep = &s
			}
			if p.component == 'z' {
				res.prefix = []string{"G", "M", "T", "-+"}
			} else {
				res.prefix = []string{"-+"}
			}
			if sep != nil {
				res.separator = canonicalize(sep.character)
			} else if p.intFormat.mandatoryDigits <= 2 {
				res.minutes = true
			}
			if p.intFormat.parseWidth != 0 {
				if sep != nil {
					res.width, res.hasWidth = float64(sep.position), true
				} else if p.intFormat.mandatoryDigits == 2 || p.intFormat.mandatoryDigits == 4 {
					res.width, res.hasWidth = float64(p.intFormat.mandatoryDigits), true
				}
			}
			res.parse = func(value string) any {
				if p.component == 'z' {
					value = substr16(value, 3, len16(value))
				}
				sign := 1.0
				if strings.HasPrefix(value, "-") {
					sign = -1
				}
				value = substr16(value, 1, len16(value))
				var oh, om float64
				switch {
				case sep != nil:
					pos := strings.Index(canonicalize(value), canonicalize(sep.character))
					if pos < 0 {
						oh = jsParseInt(value[:0])
						om = jsParseInt(value)
					} else {
						oh = jsParseInt(value[:pos])
						om = jsParseInt(value[pos+len(sep.character):])
					}
				case strings.Contains(value, ":"):
					i := strings.Index(value, ":")
					oh = jsParseInt(value[:i])
					om = jsParseInt(value[i+1:])
				default:
					nd := len16(value)
					if nd <= 2 {
						oh = jsParseInt(value)
					} else {
						oh = jsParseInt(substr16(value, 0, nd-2))
						om = jsParseInt(substr16(value, nd-2, nd))
					}
				}
				return sign * (oh*60 + om)
			}
		case part.component == 'f':
			res = &matchPart{chars: digitChars}
			if part.intFormat != nil && part.intFormat.parseWidth != 0 && part.intFormat.primary == fmtDecimal {
				ff, err := fractionalSecondsFormat(part)
				if err != nil {
					return nil, err
				}
				if ff.min == ff.max {
					res.width, res.hasWidth = float64(ff.min), true
				}
			}
			res.parse = func(value string) any {
				v, err := strconv.ParseFloat("0."+substr16(value, 0, 3), 64)
				if err != nil {
					return math.NaN()
				}
				return v * 1000
			}
		case part.intFormat != nil:
			var err error
			if res, err = generateIntegerMatcher(part.intFormat); err != nil {
				return nil, err
			}
		default:
			res = &matchPart{chars: letterChars}
			lookup := map[string]float64{}
			p := part
			switch p.component {
			case 'M', 'x':
				for i, name := range monthNames {
					if p.hasWidth && p.widthMax.set && p.widthMax.v != 0 && !math.IsNaN(p.widthMax.v) {
						lookup[substr16(name, 0, int(p.widthMax.v))] = float64(i + 1)
					} else {
						lookup[name] = float64(i + 1)
					}
				}
			case 'F':
				for i, name := range dayNames {
					if i == 0 {
						continue
					}
					if p.hasWidth && p.widthMax.set && p.widthMax.v != 0 && !math.IsNaN(p.widthMax.v) {
						lookup[substr16(name, 0, int(p.widthMax.v))] = float64(i)
					} else {
						lookup[name] = float64(i)
					}
				}
			case 'P':
				lookup["am"], lookup["AM"] = 0, 0
				lookup["pm"], lookup["PM"] = 1, 1
			default:
				return nil, errValue("D3133", string(rune(p.component)))
			}
			res.parse = func(value string) any {
				if v, ok := lookup[value]; ok {
					return v
				}
				return nil
			}
		}
		res.component = part.component
		parts = append(parts, res)
	}
	return parts, nil
}

// canonicalize upper-cases a string for case-insensitive comparison,
// keeping its length.
func canonicalize(s string) string {
	if isASCII(s) {
		return strings.ToUpper(s)
	}
	r := []rune(s)
	for i, ch := range r {
		up := []rune(strings.ToUpper(string(ch)))
		if len(up) == 1 && !(ch >= 128 && up[0] < 128) {
			r[i] = up[0]
		}
	}
	return string(r)
}

const (
	failedFlag  = 1
	visitedFlag = 2
)

type cursor struct {
	start func(pos int)
	next  func() int
}

// matchParts matches a timestamp against the parts of a picture string
// like a backtracking regex, without revisiting a part at a position.
func matchParts(parts []*matchPart, timestamp string) []string {
	count := len(parts)
	orig := []rune(timestamp)
	if count == 0 {
		if len(orig) == 0 {
			return []string{}
		}
		return nil
	}
	text := []rune(canonicalize(timestamp))
	length := len(text)
	stride := length + 1
	memo := make([]byte, stride*count)
	lowestTried := make([]int, stride*count)
	literalStarts := map[string][]bool{}
	runEnds := map[string][]int{}
	charAt := func(i int) rune {
		if i < 0 || i >= length {
			return -1
		}
		return text[i]
	}
	literalAt := func(lit string, pos int) bool {
		starts, ok := literalStarts[lit]
		if !ok {
			l := []rune(lit)
			overlap := make([]int, len(l))
			for ii, kk := 1, 0; ii < len(l); ii++ {
				for kk > 0 && l[ii] != l[kk] {
					kk = overlap[kk-1]
				}
				if l[ii] == l[kk] {
					kk++
				}
				overlap[ii] = kk
			}
			starts = make([]bool, stride)
			if len(l) == 0 {
				for i := range starts {
					starts[i] = true
				}
			} else {
				for ii, kk := 0, 0; ii < length; ii++ {
					for kk > 0 && text[ii] != l[kk] {
						kk = overlap[kk-1]
					}
					if text[ii] == l[kk] {
						kk++
					}
					if kk == len(l) {
						starts[ii-kk+1] = true
						kk = overlap[kk-1]
					}
				}
			}
			literalStarts[lit] = starts
		}
		return pos >= 0 && pos < len(starts) && starts[pos]
	}
	runEnd := func(chars string, pos int) int {
		ends, ok := runEnds[chars]
		if !ok {
			ends = make([]int, stride)
			ends[length] = length
			for ii := length - 1; ii >= 0; ii-- {
				if strings.ContainsRune(chars, text[ii]) {
					ends[ii] = ends[ii+1]
				} else {
					ends[ii] = ii
				}
			}
			runEnds[chars] = ends
		}
		return ends[pos]
	}
	startsWith := func(s string, pos int) bool {
		r := []rune(s)
		if pos+len(r) > length {
			return false
		}
		return string(text[pos:pos+len(r)]) == s
	}
	nextWords := func(pos int) []string {
		ch := charAt(pos)
		if ch >= 0 && ch < 128 {
			if w, ok := wordsByInitial[byte(ch)]; ok {
				return w
			}
			if strings.ContainsRune(wordSeps, ch) {
				return []string{string(ch)}
			}
		}
		return nil
	}
	cursors := make([]cursor, count)
	for index, part := range parts {
		base := index * stride
		part := part
		if part.words {
			var positions []int
			var options [][]string
			var tried []int
			depth := 0
			push := func(pos int) {
				if depth < len(positions) {
					positions[depth] = pos
					options[depth] = nextWords(pos)
					tried[depth] = 0
				} else {
					positions = append(positions, pos)
					options = append(options, nextWords(pos))
					tried = append(tried, 0)
				}
				depth++
			}
			cursors[index] = cursor{
				start: func(pos int) {
					depth = 0
					if memo[base+pos]&visitedFlag == 0 {
						push(pos)
					}
				},
				next: func() int {
					for depth > 0 {
						top := depth - 1
						if tried[top] < len(options[top]) {
							word := options[top][tried[top]]
							tried[top]++
							pos := positions[top] + len([]rune(word))
							if startsWith(word, positions[top]) && pos <= length && memo[base+pos]&visitedFlag == 0 {
								memo[base+pos] |= visitedFlag
								push(pos)
							}
						} else {
							depth--
							if top > 0 {
								return positions[top]
							}
						}
					}
					return -1
				},
			}
			continue
		}
		low, high, key, first := 0, -1, -1, -1
		only := func(end int) { low, high = end, end }
		cursors[index] = cursor{
			start: func(pos int) {
				low, high, key, first = 0, -1, -1, -1
				if part.literal != nil {
					if literalAt(*part.literal, pos) {
						only(pos + part.literalLen)
					}
					return
				}
				from := pos
				for _, pre := range part.prefix {
					if from == length || !strings.ContainsRune(pre, charAt(from)) {
						return
					}
					from++
				}
				if part.separator != "" {
					head := runEnd(part.chars, from)
					if head == from || !startsWith(part.separator, head) {
						return
					}
					from = head + len([]rune(part.separator))
				}
				end := runEnd(part.chars, from)
				if end == from {
					return
				}
				if part.hasWidth {
					if !(part.width > 0) || float64(from)+part.width > float64(end) {
						return
					}
					end = from + int(part.width)
				}
				if part.minutes && charAt(end) == ':' && end+1 <= length && runEnd(digitChars, end+1) >= end+3 {
					first = end + 3
				}
				if !part.hasWidth && !part.ordinal {
					key = base + end
					low = from + 1
					if lowestTried[key] == 0 {
						high = end
					} else {
						high = min(end, lowestTried[key]-2)
					}
					return
				}
				if !part.ordinal {
					only(end)
				} else if end+2 <= length {
					suf := string(text[end : end+2])
					for _, o := range ordinalSuffixes {
						if o == suf {
							only(end + 2)
							break
						}
					}
				}
			},
			next: func() int {
				if first != -1 {
					e := first
					first = -1
					return e
				}
				if high < low {
					return -1
				}
				if key != -1 {
					lowestTried[key] = high + 1
				}
				h := high
				high--
				return h
			},
		}
	}
	starts := make([]int, count)
	ends := make([]int, count)
	depth := 0
	enter := func(index, pos int) {
		starts[index] = pos
		cursors[index].start(pos)
		depth = index + 1
	}
	enter(0, 0)
	for depth > 0 {
		index := depth - 1
		end := cursors[index].next()
		if end == -1 {
			memo[index*stride+starts[index]] |= failedFlag
			depth--
		} else if index == count-1 {
			if end == length {
				ends[index] = end
				out := make([]string, count)
				for ii := range out {
					out[ii] = string(orig[starts[ii]:ends[ii]])
				}
				return out
			}
		} else if memo[(index+1)*stride+end]&failedFlag == 0 {
			ends[index] = end
			enter(index+1, end)
		}
	}
	return nil
}

func fnParseInteger(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	f, err := analyseIntegerPicture(str(arg(a, 1)))
	if err != nil {
		return nil, err
	}
	m, err := generateIntegerMatcher(f)
	if err != nil {
		return nil, err
	}
	return m.parse(str(v)), nil
}

func parseDateTime(c *call, timestamp, picture string) (any, error) {
	spec, err := analyseDateTimePicture(picture, len16(timestamp))
	if err != nil {
		return nil, err
	}
	if spec == nil {
		return nil, nil
	}
	mparts, err := generateDateTimeMatcher(spec)
	if err != nil {
		return nil, err
	}
	info := matchParts(mparts, timestamp)
	if info == nil {
		return nil, nil
	}
	const (
		dmA = 161
		dmB = 130
		dmC = 84
		dmD = 72
		tmA = 23
		tmB = 47
	)
	components := map[byte]any{}
	for i, mp := range mparts {
		if mp.parse != nil {
			components[mp.component] = mp.parse(info[i])
		}
	}
	if len(components) == 0 {
		return nil, nil
	}
	mask := 0
	shift := func(v any) {
		mask <<= 1
		if truthy(v) {
			mask++
		}
	}
	isType := func(t int) bool { return (^t&mask) == 0 && (t&mask) != 0 }
	for _, p := range []byte("YXMxWwdD") {
		shift(components[p])
	}
	dateA := isType(dmA)
	dateB := !dateA && isType(dmB)
	dateC := isType(dmC)
	dateD := !dateC && isType(dmD)
	mask = 0
	for _, p := range []byte("PHhmsf") {
		shift(components[p])
	}
	timeA := isType(tmA)
	timeB := !timeA && isType(tmB)
	dateComps := "YMD"
	switch {
	case dateB:
		dateComps = "YD"
	case dateC:
		dateComps = "XxwF"
	case dateD:
		dateComps = "XWF"
	}
	timeComps := "Hmsf"
	if timeB {
		timeComps = "Phmsf"
	}
	now := jsDate{float64(c.ev.timestamp.UnixMilli())}
	startSpecified, endSpecified := false, false
	for _, p := range []byte(dateComps + timeComps) {
		if components[p] == nil {
			if startSpecified {
				if strings.IndexByte("MDd", p) != -1 {
					components[p] = 1.0
				} else {
					components[p] = 0.0
				}
				endSpecified = true
			} else {
				components[p] = dateTimeFragment(now, p)
			}
		} else {
			startSpecified = true
			if endSpecified {
				return nil, &Error{Code: "D3136"}
			}
		}
	}
	numOf := func(p byte) float64 {
		v := components[p]
		switch x := v.(type) {
		case float64:
			return x
		case nil:
			return math.NaN()
		}
		return num(v)
	}
	if m := numOf('M'); m > 0 {
		components['M'] = m - 1
	} else {
		components['M'] = 0.0
	}
	if dateB {
		firstJan := dateUTC(numOf('Y'), 0, 1, 0, 0, 0, 0)
		offset := (numOf('d') - 1) * millisInADay
		_, mo, d, _, _, _, _, _ := jsDate{timeClip(firstJan + offset)}.fields()
		components['M'] = mo
		components['D'] = d
	}
	if dateC || dateD {
		return nil, &Error{Code: "D3136"}
	}
	if timeB {
		h := numOf('h')
		if h == 12 {
			h = 0
		}
		if numOf('P') == 1 {
			h += 12
		}
		components['H'] = h
	}
	millis := dateUTC(numOf('Y'), numOf('M'), numOf('D'), numOf('H'), numOf('m'), numOf('s'), numOf('f'))
	tz := components['Z']
	if !truthy(tz) {
		tz = components['z']
	}
	if truthy(tz) {
		millis -= num(tz) * 60 * 1000
	}
	return millis, nil
}

var iso8601 = regexp.MustCompile(`^\d{4}(-[01]\d)?(-[0-3]\d)?(T[0-2]\d:[0-5]\d:[0-5]\d)?(\.\d+)?([+-][0-2]\d:?[0-5]\d|Z)?$`)

func fnToMillis(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	ts := str(v)
	if pic, ok := arg(a, 1).(string); ok {
		return parseDateTime(c, ts, pic)
	}
	if !iso8601.MatchString(ts) {
		return nil, errValue("D3110", ts)
	}
	return dateParse(ts), nil
}

var isoDate = regexp.MustCompile(`^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?(?:T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?)?(Z|[+-]\d{2}:?\d{2})?$`)

// dateParse is Date.parse for the ISO 8601 forms that toMillis accepts:
// date-only forms are UTC, date-time forms without an offset local time.
func dateParse(s string) float64 {
	m := isoDate.FindStringSubmatch(s)
	if m == nil {
		return math.NaN()
	}
	atoi := func(x string, def int) int {
		if x == "" {
			return def
		}
		n, _ := strconv.Atoi(x)
		return n
	}
	y, mo, d := atoi(m[1], 0), atoi(m[2], 1), atoi(m[3], 1)
	h, mi, sec := atoi(m[4], 0), atoi(m[5], 0), atoi(m[6], 0)
	if m[7] != "" && m[4] == "" {
		return math.NaN()
	}
	if m[8] != "" && m[4] == "" && m[2] != "" {
		// an offset needs a time (Date.parse("2017-10-30Z") is NaN in V8)
		return math.NaN()
	}
	frac := 0.0
	if m[7] != "" {
		f, _ := strconv.ParseFloat("0."+m[7], 64)
		frac = math.Floor(f*1000 + 1e-9)
	}
	if mo < 1 || mo > 12 || d < 1 || d > daysIn(y, mo) || h > 24 || mi > 59 || sec > 59 || (h == 24 && (mi != 0 || sec != 0 || frac != 0)) {
		return math.NaN()
	}
	t := float64(daysFromCivil(int64(y), int64(mo), int64(d)))*millisInADay + float64(h)*3600000 + float64(mi)*60000 + float64(sec)*1000 + frac
	switch {
	case m[8] == "Z":
	case m[8] != "":
		tz := strings.ReplaceAll(m[8][1:], ":", "")
		oh, _ := strconv.Atoi(tz[:2])
		om, _ := strconv.Atoi(tz[2:])
		off := float64(oh*60+om) * 60000
		if m[8][0] == '-' {
			t += off
		} else {
			t -= off
		}
	case m[4] != "":
		local := time.Date(y, time.Month(mo), d, h, mi, sec, 0, time.Local)
		_, offset := local.Zone()
		t -= float64(offset) * 1000
	}
	return t
}

func daysIn(y, m int) int {
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}
