package spoken

import (
	"strconv"
	"strings"
)

var (
	small = strings.Fields(`zero one two three four five six seven eight nine ten eleven twelve thirteen
		fourteen fifteen sixteen seventeen eighteen nineteen`)
	tens   = strings.Fields("- - twenty thirty forty fifty sixty seventy eighty ninety")
	scales = []struct {
		size int64
		name string
	}{{1e12, "trillion"}, {1e9, "billion"}, {1e6, "million"}, {1e3, "thousand"}}
	months = strings.Fields(`January February March April May June July August September October November December`)
	// The ordinals that aren't the number with "th".
	ordinals = map[string]string{
		"one": "first", "two": "second", "three": "third", "five": "fifth", "eight": "eighth", "nine": "ninth", "twelve": "twelfth",
	}
)

// maxCardinal is where a number is easier to follow digit by digit.
const maxCardinal = 1e15

// cardinal is n in words, n not being negative.
func cardinal(n int64) []string {
	var words []string
	for _, s := range scales {
		if n >= s.size {
			words = append(append(words, cardinal(n/s.size)...), s.name)
			n %= s.size
		}
	}
	if n >= 100 {
		words = append(words, small[n/100], "hundred")
		n %= 100
	}
	if n == 0 && len(words) > 0 {
		return words
	}
	if len(words) > 0 {
		words = append(words, "and")
	}
	return append(words, below100(n)...)
}

func below100(n int64) []string {
	if n < 20 {
		return []string{small[n]}
	}
	words := []string{tens[n/10]}
	if n%10 != 0 {
		words = append(words, small[n%10])
	}
	return words
}

func ordinal(n int64) []string {
	words := cardinal(n)
	last := &words[len(words)-1]
	switch special, ok := ordinals[*last]; {
	case ok:
		*last = special
	case strings.HasSuffix(*last, "y"):
		*last = strings.TrimSuffix(*last, "y") + "ieth"
	default:
		*last += "th"
	}
	return words
}

// year is n as years are said: twenty twenty six.
func year(n int64) []string {
	high, low := n/100, n%100
	switch {
	case n%1000 < 10:
		return cardinal(n)
	case low == 0:
		return append(below100(high), "hundred")
	case low < 10:
		return append(below100(high), "oh", small[low])
	}
	return append(below100(high), below100(low)...)
}

func isYear(digits string) bool {
	return len(digits) == 4 && digits >= "1900" && digits < "2100"
}

func each(digits string) []string {
	words := make([]string, 0, len(digits))
	for _, d := range digits {
		words = append(words, small[d-'0'])
	}
	return words
}

// whole is a run of digits in words. One with a zero in front is a code.
func whole(digits string) []string {
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n >= maxCardinal || (len(digits) > 1 && digits[0] == '0') {
		return each(digits)
	}
	return cardinal(n)
}

func decimal(digits, fraction string) []string {
	return append(append(whole(digits), "point"), each(fraction)...)
}
