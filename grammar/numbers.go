package grammar

import (
	"encoding/json"
	"strings"
)

// baseWords is each word's value in the lists of b named.
func baseWords(b Base, names ...string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for _, n := range names {
		for _, e := range b.Lists[n] {
			out[e.Words] = e.Value
		}
	}
	return out
}

// Digits is the digit string words of <digits> say, as "0451" for
// "zero four five one".
func Digits(b Base, words string) (string, bool) {
	digits := baseWords(b, "digit")
	var out strings.Builder
	for _, w := range strings.Fields(words) {
		var d string
		if json.Unmarshal(digits[w], &d) != nil {
			return "", false
		}
		out.WriteString(d)
	}
	return out.String(), out.Len() > 0
}

// Quantity is the number words of <quantity> say: 1500 for "fifteen
// hundred" or "one thousand five hundred", 1.5 for "one point five".
func Quantity(b Base, words string) (float64, bool) {
	numbers := baseWords(b, "zero", "unit", "teen", "tens")
	var total, group float64
	fields := strings.Fields(words)
	for i, w := range fields {
		switch w {
		case "hundred":
			group *= 100
		case "thousand", "million":
			scale := 1000.0
			if w == "million" {
				scale = 1e6
			}
			total += group * scale
			group = 0
		case "point":
			digits, ok := Digits(b, strings.Join(fields[i+1:], " "))
			if !ok {
				return 0, false
			}
			fraction := 0.0
			for j := len(digits) - 1; j >= 0; j-- {
				fraction = (fraction + float64(digits[j]-'0')) / 10
			}
			return total + group + fraction, true
		default:
			var n float64
			if json.Unmarshal(numbers[w], &n) != nil {
				return 0, false
			}
			group += n
		}
	}
	return total + group, len(fields) > 0
}
