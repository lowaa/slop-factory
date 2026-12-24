// Package metricstest reads metrics as a scrape has them. It is for tests.
package metricstest

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
)

// Scrape is a scrape's text and the values in it, by series as it is written,
// such as slop_voice_sessions_total{input="hands_free"}.
type Scrape struct {
	Text   string
	Values map[string]float64
}

// Of scrapes m from this machine.
func Of(t *testing.T, m *metrics.Metrics) *Scrape {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, metrics.Path, nil)
	r.RemoteAddr, r.Host = "127.0.0.1:1000", "127.0.0.1:7442"
	m.Handler(nil).ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return Parse(t, w.Body.String())
}

// Parse reads the text of a scrape.
func Parse(t *testing.T, text string) *Scrape {
	t.Helper()
	s := &Scrape{Text: text, Values: map[string]float64{}}
	for lines := bufio.NewScanner(strings.NewReader(text)); lines.Scan(); {
		if strings.HasPrefix(lines.Text(), "#") {
			continue
		}
		at := strings.LastIndexByte(lines.Text(), ' ')
		require.Positive(t, at, lines.Text())
		value, err := strconv.ParseFloat(lines.Text()[at+1:], 64)
		require.NoError(t, err)
		s.Values[lines.Text()[:at]] = value
	}
	return s
}

// Counted is the counters, and the histograms' counts, that aren't 0: what
// has happened. A name is without its slop_voice_ and _total.
func (s *Scrape) Counted() map[string]float64 {
	counted := map[string]float64{}
	for series, value := range s.Values {
		name, labels, _ := strings.Cut(series, "{")
		short, total := strings.CutSuffix(strings.TrimPrefix(name, "slop_voice_"), "_total")
		if value == 0 || (!total && !strings.HasSuffix(name, "_count")) || name == "slop_voice_cpu_seconds_total" {
			continue
		}
		if labels != "" {
			short += "{" + labels
		}
		counted[short] = value
	}
	return counted
}
