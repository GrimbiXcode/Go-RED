package jsonata

import (
	"math"
	"strconv"
	"strings"
)

// decimal is a number as its decimal digits: value = digits * 10^exponent
// (utils.decimalDigits in the reference).
type decimal struct {
	digits   string
	exponent int
}

func decimalDigits(value float64) decimal {
	s := numberToString(math.Abs(value))
	mant, exp, _ := strings.Cut(s, "e")
	ip, frac, _ := strings.Cut(mant, ".")
	digits := strings.TrimLeft(ip+frac, "0")
	if digits == "" {
		return decimal{digits: "0"}
	}
	e := 0
	if exp != "" {
		e, _ = strconv.Atoi(exp)
	}
	return decimal{digits: digits, exponent: e - len(frac)}
}

func zeros(n int) string {
	if n > 0 {
		return strings.Repeat("0", n)
	}
	return ""
}

func roundDecimalDigits(n decimal, dp int) decimal {
	drop := -n.exponent - dp
	if drop <= 0 {
		return n
	}
	digits := zeros(drop-len(n.digits)) + n.digits
	kept := digits[:len(digits)-drop]
	dropped := digits[len(digits)-drop:]
	lastKept := 0
	if len(kept) > 0 {
		lastKept = int(kept[len(kept)-1] - '0')
	}
	if dropped[0] > '5' || (dropped[0] == '5' && (strings.ContainsAny(dropped[1:], "123456789") || lastKept%2 == 1)) {
		ii := len(kept) - 1
		for ii >= 0 && kept[ii] == '9' {
			ii--
		}
		if ii < 0 {
			kept = "1" + zeros(len(kept))
		} else {
			kept = kept[:ii] + string(kept[ii]+1) + zeros(len(kept)-ii-1)
		}
	}
	d := strings.TrimLeft(kept, "0")
	if d == "" {
		d = "0"
	}
	return decimal{digits: d, exponent: -dp}
}

func decimalDigitsToString(n decimal, dp int) string {
	digits := n.digits
	var ip, fp string
	if n.exponent >= 0 {
		ip = digits + zeros(n.exponent)
	} else {
		digits = zeros(-n.exponent-len(digits)) + digits
		ip = digits[:len(digits)+n.exponent]
		fp = digits[len(digits)+n.exponent:]
	}
	ip = strings.TrimLeft(ip, "0")
	if ip == "" {
		ip = "0"
	}
	fp += zeros(dp - len(fp))
	if dp > 0 {
		return ip + "." + fp
	}
	return ip
}

// runes helpers mirroring the JavaScript string methods the reference
// uses on pictures (code units, which equal runes for the BMP).
type rstr []rune

func (s rstr) indexOf(sub rstr, from int) int {
	if from < 0 {
		from = 0
	}
	for i := from; i+len(sub) <= len(s); i++ {
		if string(s[i:i+len(sub)]) == string(sub) {
			return i
		}
	}
	return -1
}

func (s rstr) lastIndexOf(sub rstr) int {
	for i := len(s) - len(sub); i >= 0; i-- {
		if string(s[i:i+len(sub)]) == string(sub) {
			return i
		}
	}
	return -1
}

func (s rstr) charAt(i int) string {
	if i < 0 || i >= len(s) {
		return ""
	}
	return string(s[i])
}

func (s rstr) sub(from, to int) rstr {
	if from < 0 {
		from = 0
	}
	if to > len(s) {
		to = len(s)
	}
	if from > to {
		from, to = to, from
	}
	return s[from:to]
}

type numberPictureParts struct {
	prefix, suffix, activePart, mantissaPart rstr
	exponentPart                             rstr
	hasExponent                              bool
	integerPart, fractionalPart              rstr
	subpicture                               rstr
}

type numberPicture struct {
	integerPartGroupingPositions    []int
	regularGrouping                 int
	minimumIntegerPartSize          int
	scalingFactor                   int
	prefix                          string
	fractionalPartGroupingPositions []int
	minimumFactionalPartSize        int
	maximumFactionalPartSize        int
	minimumExponentSize             int
	suffix                          string
	picture                         rstr
}

func fnFormatNumber(c *call, a []any) (any, error) {
	v := arg(a, 0)
	if v == nil {
		return nil, nil
	}
	value := num(v)
	picture := rstr(str(arg(a, 1)))
	props := map[string]string{
		"decimal-separator":  ".",
		"grouping-separator": ",",
		"exponent-separator": "e",
		"infinity":           "Infinity",
		"minus-sign":         "-",
		"NaN":                "NaN",
		"percent":            "%",
		"per-mille":          "\u2030",
		"zero-digit":         "0",
		"digit":              "#",
		"pattern-separator":  ";",
	}
	if opts := arg(a, 2); opts != nil {
		for _, k := range objKeys(opts) {
			val, _ := objGet(opts, k)
			props[k] = str(val)
		}
	}
	zeroRunes := []rune(props["zero-digit"])
	if len(zeroRunes) == 0 {
		zeroRunes = []rune{0}
	}
	var family []string
	for i := zeroRunes[0]; i < zeroRunes[0]+10; i++ {
		family = append(family, string(i))
	}
	inFamily := func(ch string) bool {
		for _, d := range family {
			if d == ch {
				return true
			}
		}
		return false
	}
	active := append(append([]string{}, family...), props["decimal-separator"], props["exponent-separator"],
		props["grouping-separator"], props["digit"], props["pattern-separator"])
	isActive := func(ch string) bool {
		for _, x := range active {
			if x == ch {
				return true
			}
		}
		return false
	}
	dec, grp, digit := rstr(props["decimal-separator"]), rstr(props["grouping-separator"]), props["digit"]
	expSep := props["exponent-separator"]
	percent, permille := rstr(props["percent"]), rstr(props["per-mille"])

	subPictures := strings.Split(string(picture), props["pattern-separator"])
	if props["pattern-separator"] == "" {
		subPictures = splitRunes(string(picture))
	}
	if len(subPictures) > 2 {
		return nil, &Error{Code: "D3080"}
	}
	splitParts := func(sub rstr) numberPictureParts {
		var prefix, suffix rstr
		prefix = rstr{}
		for ii := 0; ii < len(sub); ii++ {
			ch := string(sub[ii])
			if isActive(ch) && ch != expSep {
				prefix = sub[:ii]
				break
			}
		}
		suffix = rstr{}
		for ii := len(sub) - 1; ii >= 0; ii-- {
			ch := string(sub[ii])
			if isActive(ch) && ch != expSep {
				suffix = sub[ii+1:]
				break
			}
		}
		activePart := sub.sub(len(prefix), len(sub)-len(suffix))
		p := numberPictureParts{prefix: prefix, suffix: suffix, activePart: activePart, subpicture: sub}
		expPos := sub.indexOf(rstr(expSep), len(prefix))
		if expPos == -1 || expPos > len(sub)-len(suffix) {
			p.mantissaPart = activePart
		} else {
			p.mantissaPart = activePart.sub(0, expPos)
			p.exponentPart = activePart.sub(expPos+1, len(activePart))
			p.hasExponent = true
		}
		decPos := p.mantissaPart.indexOf(dec, 0)
		if decPos == -1 {
			p.integerPart = p.mantissaPart
			p.fractionalPart = suffix
		} else {
			p.integerPart = p.mantissaPart.sub(0, decPos)
			p.fractionalPart = p.mantissaPart.sub(decPos+1, len(p.mantissaPart))
		}
		return p
	}
	validate := func(p numberPictureParts) error {
		code := ""
		sub := p.subpicture
		decimalPos := sub.indexOf(dec, 0)
		if decimalPos != sub.lastIndexOf(dec) {
			code = "D3081"
		}
		if sub.indexOf(percent, 0) != sub.lastIndexOf(percent) {
			code = "D3082"
		}
		if sub.indexOf(permille, 0) != sub.lastIndexOf(permille) {
			code = "D3083"
		}
		if sub.indexOf(percent, 0) != -1 && sub.indexOf(permille, 0) != -1 {
			code = "D3084"
		}
		valid := false
		for _, r := range p.mantissaPart {
			ch := string(r)
			if inFamily(ch) || ch == digit {
				valid = true
				break
			}
		}
		if !valid {
			code = "D3085"
		}
		for _, r := range p.activePart {
			if !isActive(string(r)) {
				code = "D3086"
				break
			}
		}
		if decimalPos != -1 {
			if sub.charAt(decimalPos-1) == string(grp) || sub.charAt(decimalPos+1) == string(grp) {
				code = "D3087"
			}
		} else if p.integerPart.charAt(len(p.integerPart)-1) == string(grp) {
			code = "D3088"
		}
		if sub.indexOf(append(append(rstr{}, grp...), grp...), 0) != -1 {
			code = "D3089"
		}
		optPos := p.integerPart.indexOf(rstr(digit), 0)
		if optPos != -1 {
			for _, r := range p.integerPart[:optPos] {
				if inFamily(string(r)) {
					code = "D3090"
					break
				}
			}
		}
		optPos = p.fractionalPart.lastIndexOf(rstr(digit))
		if optPos != -1 {
			for _, r := range p.fractionalPart[optPos:] {
				if inFamily(string(r)) {
					code = "D3091"
					break
				}
			}
		}
		if p.hasExponent && len(p.exponentPart) > 0 && (sub.indexOf(percent, 0) != -1 || sub.indexOf(permille, 0) != -1) {
			code = "D3092"
		}
		if p.hasExponent {
			bad := len(p.exponentPart) == 0
			for _, r := range p.exponentPart {
				if !inFamily(string(r)) {
					bad = true
				}
			}
			if bad {
				code = "D3093"
			}
		}
		if code != "" {
			return &Error{Code: code}
		}
		return nil
	}
	countDigits := func(s rstr, withOptional bool) int {
		n := 0
		for _, r := range s {
			ch := string(r)
			if inFamily(ch) || (withOptional && ch == digit) {
				n++
			}
		}
		return n
	}
	analyse := func(p numberPictureParts) numberPicture {
		groupingPositions := func(part rstr, toLeft bool) []int {
			var positions []int
			pos := part.indexOf(grp, 0)
			for pos != -1 {
				var s rstr
				if toLeft {
					s = part.sub(0, pos)
				} else {
					s = part.sub(pos, len(part))
				}
				positions = append(positions, countDigits(s, true))
				pos = p.integerPart.indexOf(grp, pos+1)
			}
			return positions
		}
		intPositions := groupingPositions(p.integerPart, false)
		regular := func(indexes []int) int {
			if len(indexes) == 0 {
				return 0
			}
			gcd := func(a, b int) int {
				for b != 0 {
					a, b = b, a%b
				}
				return a
			}
			factor := indexes[0]
			for _, i := range indexes[1:] {
				factor = gcd(factor, i)
			}
			for index := 1; index <= len(indexes); index++ {
				found := false
				for _, i := range indexes {
					if i == index*factor {
						found = true
						break
					}
				}
				if !found {
					return 0
				}
			}
			return factor
		}
		np := numberPicture{
			integerPartGroupingPositions:    intPositions,
			regularGrouping:                 regular(intPositions),
			fractionalPartGroupingPositions: groupingPositions(p.fractionalPart, true),
			prefix:                          string(p.prefix),
			suffix:                          string(p.suffix),
			picture:                         p.subpicture,
		}
		np.minimumIntegerPartSize = countDigits(p.integerPart, false)
		np.scalingFactor = np.minimumIntegerPartSize
		np.minimumFactionalPartSize = countDigits(p.fractionalPart, false)
		np.maximumFactionalPartSize = countDigits(p.fractionalPart, true)
		if np.minimumIntegerPartSize == 0 && np.maximumFactionalPartSize == 0 {
			if p.hasExponent {
				np.minimumFactionalPartSize = 1
				np.maximumFactionalPartSize = 1
			} else {
				np.minimumIntegerPartSize = 1
			}
		}
		if p.hasExponent && np.minimumIntegerPartSize == 0 && p.integerPart.indexOf(rstr(digit), 0) != -1 {
			np.minimumIntegerPartSize = 1
		}
		if np.minimumIntegerPartSize == 0 && np.minimumFactionalPartSize == 0 {
			np.minimumFactionalPartSize = 1
		}
		if p.hasExponent {
			np.minimumExponentSize = countDigits(p.exponentPart, false)
		}
		return np
	}
	var parts []numberPictureParts
	for _, sp := range subPictures {
		parts = append(parts, splitParts(rstr(sp)))
	}
	for _, p := range parts {
		if err := validate(p); err != nil {
			return nil, err
		}
	}
	var vars []numberPicture
	for _, p := range parts {
		vars = append(vars, analyse(p))
	}
	minus := props["minus-sign"]
	zero := props["zero-digit"]
	if len(vars) == 1 {
		neg := vars[0]
		neg.prefix = minus + neg.prefix
		vars = append(vars, neg)
	}
	if math.IsNaN(value) {
		return props["NaN"], nil
	}
	pic := vars[1]
	if value >= 0 {
		pic = vars[0]
	}
	adjusted := value
	if pic.picture.indexOf(percent, 0) != -1 {
		adjusted = value * 100
	} else if pic.picture.indexOf(permille, 0) != -1 {
		adjusted = value * 1000
	}
	if math.IsInf(adjusted, 0) {
		return pic.prefix + props["infinity"] + pic.suffix, nil
	}
	mantissa := decimalDigits(adjusted)
	exponent, hasExponent := 0, false
	if pic.minimumExponentSize != 0 {
		hasExponent = true
		if mantissa.digits != "0" {
			exponent = len(mantissa.digits) + mantissa.exponent - pic.scalingFactor
		}
		mantissa.exponent -= exponent
	}
	rounded := roundDecimalDigits(mantissa, pic.maximumFactionalPartSize)
	if hasExponent && rounded.digits != "0" && len(rounded.digits)+rounded.exponent > pic.scalingFactor {
		rounded = roundDecimalDigits(decimal{digits: rounded.digits, exponent: rounded.exponent - 1}, pic.maximumFactionalPartSize)
		exponent++
	}
	makeString := func(s string) string {
		if zero == "0" {
			return s
		}
		var sb strings.Builder
		for _, r := range s {
			if r >= '0' && r <= '9' {
				sb.WriteString(family[r-'0'])
			} else {
				sb.WriteRune(r)
			}
		}
		return sb.String()
	}
	sv := rstr(makeString(decimalDigitsToString(rounded, pic.maximumFactionalPartSize)))
	if dp := sv.indexOf(rstr("."), 0); dp == -1 {
		sv = append(sv, dec...)
	} else {
		sv = append(append(append(rstr{}, sv[:dp]...), dec...), sv[dp+1:]...)
	}
	zr := rstr(zero)
	for len(sv) > 0 && sv.charAt(0) == string(zr) {
		sv = sv[1:]
	}
	for len(sv) > 0 && sv.charAt(len(sv)-1) == string(zr) {
		sv = sv[:len(sv)-1]
	}
	decimalPos := sv.indexOf(dec, 0)
	padLeft := pic.minimumIntegerPartSize - decimalPos
	padRight := pic.minimumFactionalPartSize - (len(sv) - decimalPos - 1)
	if padLeft > 0 {
		sv = append(rstr(strings.Repeat(zero, padLeft)), sv...)
	}
	if padRight > 0 {
		sv = append(sv, rstr(strings.Repeat(zero, padRight))...)
	}
	insert := func(s rstr, at int, ins rstr) rstr {
		if at < 0 {
			at = 0
		}
		if at > len(s) {
			at = len(s)
		}
		out := append(rstr{}, s[:at]...)
		out = append(out, ins...)
		return append(out, s[at:]...)
	}
	decimalPos = sv.indexOf(dec, 0)
	if pic.regularGrouping > 0 {
		groupCount := int(math.Floor(float64(decimalPos-1) / float64(pic.regularGrouping)))
		for group := 1; group <= groupCount; group++ {
			sv = insert(sv, decimalPos-group*pic.regularGrouping, grp)
		}
	} else {
		for _, pos := range pic.integerPartGroupingPositions {
			if decimalPos > pos {
				sv = insert(sv, decimalPos-pos, grp)
				decimalPos++
			}
		}
	}
	decimalPos = sv.indexOf(dec, 0)
	for _, pos := range pic.fractionalPartGroupingPositions {
		sv = insert(sv, pos+decimalPos+1, grp)
	}
	decimalPos = sv.indexOf(dec, 0)
	if pic.picture.indexOf(dec, 0) == -1 || decimalPos == len(sv)-1 {
		sv = sv[:len(sv)-1]
	}
	if hasExponent {
		se := makeString(strconv.Itoa(int(math.Abs(float64(exponent)))))
		if pl := pic.minimumExponentSize - len([]rune(se)); pl > 0 {
			se = strings.Repeat(zero, pl) + se
		}
		sign := ""
		if exponent < 0 {
			sign = minus
		}
		sv = append(sv, rstr(expSep+sign+se)...)
	}
	return pic.prefix + string(sv) + pic.suffix, nil
}

func splitRunes(s string) []string {
	var out []string
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}
