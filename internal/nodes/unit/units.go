package unit

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
)

// dimension has the exponents of metre, kilogram, second, ampere, kelvin,
// mole, candela and of "normal": gas at standard conditions is no other
// volume but another quantity.
type dimension [8]int

const (
	metre = iota
	kilogram
	second
	ampere
	kelvin
	mole
	candela
	normal
)

// measure is a unit: value in SI units = value × factor + offset.
type measure struct {
	dim            dimension
	factor, offset float64
}

func dim(exponents ...int) (d dimension) { copy(d[:], exponents); return d }

// The units by their usual sign. prefixes says which SI prefixes one takes.
var units = map[string]measure{}

func init() {
	add := func(d dimension, prefixes string, list map[string]float64) {
		for name, factor := range list {
			units[name] = measure{dim: d, factor: factor}
			for _, p := range strings.Fields(prefixes) {
				units[p+name] = measure{dim: d, factor: factor * prefix[p]}
			}
		}
	}
	add(dim(1), "n µ u m c d k", map[string]float64{"m": 1})
	add(dim(1), "", map[string]float64{"in": 0.0254, "ft": 0.3048, "yd": 0.9144, "mi": 1609.344})
	add(dim(3), "µ u m c d h", map[string]float64{"l": 1e-3, "L": 1e-3})
	add(dim(3), "", map[string]float64{"gal": 3.785411784e-3, "bbl": 0.158987294928})
	add(dim(3, 0, 0, 0, 0, 0, 0, 1), "", map[string]float64{"Nm³": 1, "Nm3": 1, "Nl": 1e-3, "NL": 1e-3})
	add(dim(0, 1), "n µ u m k", map[string]float64{"g": 1e-3})
	add(dim(0, 1), "k", map[string]float64{"t": 1000})
	add(dim(0, 1), "", map[string]float64{"lb": 0.45359237, "oz": 0.028349523125})
	add(dim(0, 0, 1), "n µ u m", map[string]float64{"s": 1})
	add(dim(0, 0, 1), "", map[string]float64{"min": 60, "h": 3600, "d": 86400})
	add(dim(0, 0, -1), "k M G", map[string]float64{"Hz": 1})
	add(dim(0, 0, -1), "", map[string]float64{"rpm": 1.0 / 60})
	add(dim(1, 1, -2), "m k M", map[string]float64{"N": 1})
	add(dim(-1, 1, -2), "m h k M G", map[string]float64{"Pa": 1})
	add(dim(-1, 1, -2), "µ u m", map[string]float64{"bar": 1e5})
	add(dim(-1, 1, -2), "", map[string]float64{"psi": 6894.757293168, "atm": 101325, "mmHg": 133.322387415, "Torr": 101325.0 / 760, "mH2O": 9806.65, "mmH2O": 9.80665, "inH2O": 249.08891})
	add(dim(2, 1, -2), "m k M G T", map[string]float64{"J": 1, "Wh": 3600})
	add(dim(2, 1, -2), "k", map[string]float64{"cal": 4.184})
	add(dim(2, 1, -2), "", map[string]float64{"BTU": 1055.05585262})
	add(dim(2, 1, -3), "n µ u m k M G", map[string]float64{"W": 1})
	add(dim(2, 1, -3), "m k M", map[string]float64{"VA": 1, "var": 1})
	add(dim(2, 1, -3), "", map[string]float64{"PS": 735.49875, "hp": 745.69987158227022})
	add(dim(0, 0, 0, 1), "n µ u m k", map[string]float64{"A": 1})
	add(dim(0, 0, 1, 1), "m k", map[string]float64{"Ah": 3600})
	add(dim(2, 1, -3, -1), "µ u m k M", map[string]float64{"V": 1})
	add(dim(2, 1, -3, -2), "µ u m k M G", map[string]float64{"Ω": 1, "Ohm": 1, "ohm": 1})
	add(dim(-2, -1, 3, 2), "n µ u m k", map[string]float64{"S": 1})
	add(dim(-2, -1, 4, 2), "p n µ u m", map[string]float64{"F": 1})
	add(dim(0, 0, 0, 0, 1), "m", map[string]float64{"K": 1})
	add(dim(0, 0, 0, 0, 0, 1), "µ u m k", map[string]float64{"mol": 1})
	add(dim(-2, 0, 0, 0, 0, 0, 1), "k", map[string]float64{"lx": 1, "lux": 1})
	add(dim(), "", map[string]float64{"1": 1, "%": 1e-2, "‰": 1e-3, "ppm": 1e-6, "ppb": 1e-9})
	kelvins := dim(0, 0, 0, 0, 1)
	for _, name := range []string{"°C", "C", "degC", "Celsius"} {
		units[name] = measure{kelvins, 1, 273.15}
	}
	for _, name := range []string{"°F", "F°", "degF", "Fahrenheit"} {
		units[name] = measure{kelvins, 5.0 / 9, 459.67 * 5 / 9}
	}
	// The names of compounds that are written without a sign between.
	for name, same := range map[string]string{
		"Nm": "N·m", "kNm": "kN·m", "km/h": "km/h", "kph": "km/h", "mph": "mi/h", "gpm": "gal/min", "cfm": "ft³/min", "kvar": "kvar",
	} {
		if m, err := parse(same); err == nil {
			units[name] = m
		}
	}
}

var prefix = map[string]float64{"p": 1e-12, "n": 1e-9, "µ": 1e-6, "u": 1e-6, "m": 1e-3, "c": 1e-2, "d": 1e-1, "h": 1e2, "k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12}

// powers are how a square or cube is written.
var powers = []struct {
	suffix string
	n      int
}{{"^2", 2}, {"^3", 3}, {"²", 2}, {"³", 3}, {"2", 2}, {"3", 3}, {"^-1", -1}, {"⁻¹", -1}, {"-1", -1}}

// parse reads a unit such as "m³/h" or "kWh/(m²·d)".
func parse(text string) (measure, error) {
	text = strings.ReplaceAll(strings.TrimSpace(text), "μ", "µ") // the Greek letter
	if text == "" {
		return measure{}, fmt.Errorf("there is no unit")
	}
	if m, ok := units[text]; ok {
		return m, nil
	}
	above, below, _ := strings.Cut(text, "/")
	below = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(below), "("), ")")
	out := measure{factor: 1}
	for i, part := range []string{above, below} {
		if i == 1 && part == "" {
			if strings.Contains(text, "/") {
				return out, fmt.Errorf("%q is not a known unit", text)
			}
			continue
		}
		for _, name := range strings.FieldsFunc(part, func(r rune) bool { return strings.ContainsRune("·*⋅ ", r) }) {
			m, n, ok := single(name)
			if !ok || m.offset != 0 {
				return out, fmt.Errorf("%q is not a known unit", text)
			}
			if i == 1 {
				n = -n
			}
			out.factor *= math.Pow(m.factor, float64(n))
			for j := range out.dim {
				out.dim[j] += n * m.dim[j]
			}
		}
	}
	return out, nil
}

// single reads a unit with an exponent.
func single(name string) (m measure, n int, ok bool) {
	if m, ok = units[name]; ok {
		return m, 1, true
	}
	for _, p := range powers {
		if rest, has := strings.CutSuffix(name, p.suffix); has {
			if m, ok = units[rest]; ok && m.offset == 0 {
				return m, p.n, true
			}
		}
	}
	return m, 0, false
}

// convert turns a value from one unit into another of the same dimension.
func convert(value float64, from, to measure) float64 {
	if from == to {
		return value
	}
	si := value*from.factor + from.offset
	out := (si - to.offset) / to.factor
	if out == 0 || math.IsInf(out, 0) || math.IsNaN(out) {
		return out
	}
	// Without the last digits, where only the calculation differs. An offset
	// takes some of them.
	size := math.Abs(out)
	if from.offset != 0 || to.offset != 0 {
		size = max(size, math.Abs(to.offset/to.factor))
	}
	digits := math.Pow(10, 13-math.Ceil(math.Log10(size)))
	if rounded := math.Round(out*digits) / digits; digits > 0 && !math.IsInf(digits, 0) && !math.IsNaN(rounded) && !math.IsInf(rounded, 0) {
		return rounded
	}
	return out
}

// names lists the units, for tests.
func names() []string { return slices.Sorted(maps.Keys(units)) }
