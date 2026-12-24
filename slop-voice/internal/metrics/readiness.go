package metrics

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

// askFor bounds a scrape, which its reader waits only so long for.
const askFor = 6 * time.Second

var (
	readyDesc = prometheus.NewDesc("slop_voice_ready", "Whether voice can be used: 1 or 0.", nil, nil)
	stateDesc = prometheus.NewDesc("slop_voice_provider_state", "1 for the state each selected provider is in, and 0 for the others.", []string{"kind", "state"}, nil)
)

// readiness asks at each scrape, so that it is never out of date.
type readiness struct {
	ask func(context.Context) *service.Readiness
}

// Describe implements prometheus.Collector.
func (*readiness) Describe(ch chan<- *prometheus.Desc) {
	ch <- readyDesc
	ch <- stateDesc
}

// Collect implements prometheus.Collector.
func (r *readiness) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), askFor)
	defer cancel()
	now := r.ask(ctx)
	ch <- prometheus.MustNewConstMetric(readyDesc, prometheus.GaugeValue, number(now.Ready))
	for _, kind := range config.Kinds() {
		is := now.Components[kind]
		if is == nil {
			continue
		}
		for _, s := range states {
			ch <- prometheus.MustNewConstMetric(stateDesc, prometheus.GaugeValue, number(is.State == s), string(kind), string(s))
		}
	}
}

func number(yes bool) float64 {
	if yes {
		return 1
	}
	return 0
}
