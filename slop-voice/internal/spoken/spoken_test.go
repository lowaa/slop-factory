package spoken_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-voice/internal/spoken"
)

// said shows tokens as text, with letters to spell between dashes.
func said(tokens []spoken.Token) string {
	var b strings.Builder
	for _, t := range tokens {
		switch {
		case t.Mark != 0:
			b.WriteString(string(t.Mark))
		case t.Letters:
			b.WriteString(" -" + t.Word + "-")
		default:
			b.WriteString(" " + t.Word)
		}
	}
	return strings.TrimSpace(b.String())
}

func none(string) bool { return false }

func TestTokens(t *testing.T) {
	for text, want := range map[string]string{
		"":                                  "",
		"The build failed, again.":          "The build failed, again.",
		"It isn’t “done” yet… is it?!":      "It isn't“ done” yet. is it?!",
		"(see below) [here] <that>":         "( see below)( here) that",
		"one - two — three -- four":         "one— two— three— four",
		"`code` and **bold**":               "code and bold",
		"e.g. this, i.e. that, etc.":        "for example this, that is that, et cetera",
		"A → B":                             "A to B",
		"0 7 13 20 42 100 101 999":          "zero seven thirteen twenty forty two one hundred one hundred and one nine hundred and ninety nine",
		"1000 1,234 100000":                 "one thousand one thousand two hundred and thirty four one hundred thousand",
		"2,000,001 5000000000":              "two million and one five billion",
		"1234567890123456":                  "one two three four five six seven eight nine zero one two three four five six",
		"99999999999999999999":              strings.TrimSpace(strings.Repeat("nine ", 20)),
		"007":                               "zero zero seven",
		"1900 1905 1999 2000 2009 2026":     "nineteen hundred nineteen oh five nineteen ninety nine two thousand two thousand and nine twenty twenty six",
		"2026 files, 2,026 files, #2026":    "twenty twenty six files, two thousand and twenty six files, number two thousand and twenty six",
		"97.5% 3.10 0.05":                   "ninety seven point five percent three point one zero zero point zero five",
		"-5 +3 ~10":                         "minus five plus three about ten",
		"1st 2nd 3rd 4th 12th 20th 21st":    "first second third fourth twelfth twentieth twenty first",
		"100th 0th":                         "one hundredth zeroth",
		"1s 2s 300ms 300 ms 1 ms 1.5 GB":    "one second two seconds three hundred milliseconds three hundred milliseconds one millisecond one point five gigabytes",
		"5m 3x 10k, 1h":                     "five minutes three times ten thousand, one hour",
		"plan B, 3 s, 5. MB":                "plan B, three s, five. MB",
		"$1 $5 £2.50 €10k":                  "one dollar five dollars two point five zero pounds ten thousand euros",
		"2026-12-23 2026-13-01":             "the twenty third of December twenty twenty six two thousand and twenty six thirteen zero one",
		"14:30 9:05 10:00 00:15 0:30 25:00": "fourteen thirty nine oh five ten o'clock zero fifteen zero thirty twenty five zero zero",
		"1.28.0 v1.32.1 v2":                 "one point twenty eight point zero version one point thirty two point one v two",
		"10-20 2–3s 1.5-2":                  "ten to twenty two to three seconds one point five to two",
		"a22131ee deadbeef 1234567":         "-a- two two one three one -e- deadbeef one million two hundred and thirty four thousand five hundred and sixty seven",
		"U.S. a.m.":                         "-US-. -am-.",
		"internal/onnx/link.go":             "internal slash onnx slash link dot go",
		"./test.sh /etc .env docs/":         "test dot sh etc env docs",
		"https://example.com/a_b":           "example dot com slash a b",
		"getUserName HTTPServer PRs iOS":    "get User Name HTTP Server PRs i OS",
		"snake_case well-known a+b x=1":     "snake case well known a plus b x equals one",
		"t235 t234's UTF-8 int64":           "t two hundred and thirty five t two hundred and thirty four's UTF eight int sixty four",
		"me@example.com R&D C++":            "me at example dot com R and D C plus plus",
		"no!! 5foo":                         "no! five foo",
		"café naïve":                        "café naïve",
		"🎉 done ✅":                          "done",
		"5x5 80%":                           "five x five eighty percent",
		"99999999999999999999th":            strings.TrimSpace(strings.Repeat("nine ", 20)) + " th",
	} {
		assert.Equal(t, want, said(spoken.Tokens(text, none)), text)
	}
}

func TestLeavesKnownWordsWhole(t *testing.T) {
	known := map[string]bool{"k8s": true, "C++": true, "Node.js": true, "etc": true, "GitHub": true, "Yahoo!": true, "int": true}
	got := spoken.Tokens(`(k8s) C++, "Node.js!" etc. my-k8s-GitHub/C++ k8s (Yahoo!) x-int64`, func(w string) bool { return known[w] })
	assert.Equal(t, `( k8s) C++, Node.js! etc. my k8s GitHub slash C plus plus k8s( Yahoo!) x int sixty four`, said(got))
}
