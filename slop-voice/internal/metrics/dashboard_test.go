package metrics_test

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/metricstest"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

const dashboard = "../../deploy/monitoring/slop_voice_dashboard.json"

var (
	selector = regexp.MustCompile(`(slop_voice_\w+)(?:\{([^}]*)\})?`)
	matcher  = regexp.MustCompile(`(\w+)=(~?)"([^"]*)"`)
	label    = regexp.MustCompile(`(\w+)="([^"]*)"`)
)

// everything is a scrape of a service that has all there is to tell of.
func everything(t *testing.T) *metricstest.Scrape {
	t.Helper()
	sys := t.TempDir()
	card := filepath.Join(sys, "devices", "0000:03:00.0")
	require.NoError(t, os.MkdirAll(filepath.Join(card, "drm", "renderD128"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(sys, "class", "drm", "card0"), 0o700))
	require.NoError(t, os.Symlink(card, filepath.Join(sys, "class", "drm", "card0", "device")))
	for name, value := range map[string]string{"vendor": "0x1002", "device": "0x1", "mem_info_vram_total": "100", "mem_info_vram_used": "50", "gpu_busy_percent": "5"} {
		require.NoError(t, os.WriteFile(filepath.Join(card, name), []byte(value), 0o600))
	}
	components := map[config.Kind]*service.Component{}
	for _, k := range config.Kinds() {
		components[k] = &service.Component{State: service.Ready}
	}
	return metricstest.Of(t, metrics.New(&metrics.Options{
		Cards: &devices.Finder{Sys: sys}, Readiness: func(context.Context) *service.Readiness { return &service.Readiness{Components: components} },
	}))
}

// series are a scrape's, by name, each with its labels.
func series(s *metricstest.Scrape) map[string][]map[string]string {
	all := map[string][]map[string]string{}
	for text := range s.Values {
		name, labels, _ := strings.Cut(text, "{")
		has := map[string]string{}
		for _, m := range label.FindAllStringSubmatch(labels, -1) {
			has[m[1]] = m[2]
		}
		all[name] = append(all[name], has)
	}
	return all
}

func has(all []map[string]string, name, value string) bool {
	return slices.ContainsFunc(all, func(labels map[string]string) bool { return labels[name] == value })
}

// The dashboard asks only for what there is, down to each label's value, and
// for all of it.
func TestTheDashboardShowsWhatIsExported(t *testing.T) {
	t.Parallel()
	exported := series(everything(t))
	raw, err := os.ReadFile(dashboard)
	require.NoError(t, err)
	var d struct {
		Panels []struct {
			Title, Type string
			Targets     []struct{ Expr string }
		}
	}
	require.NoError(t, json.Unmarshal(raw, &d))
	shown := map[string]bool{}
	for _, p := range d.Panels {
		if p.Type == "row" {
			continue
		}
		assert.NotEmpty(t, p.Targets, p.Title)
		for _, target := range p.Targets {
			used := selector.FindAllStringSubmatch(target.Expr, -1)
			if !strings.Contains(target.Expr, "vector(") { // the targets' own numbers
				assert.NotEmpty(t, used, "%s: %s", p.Title, target.Expr)
			}
			for _, m := range used {
				name := m[1]
				shown[family(name)] = true
				if !assert.Contains(t, exported, name, p.Title) {
					continue
				}
				for _, want := range matcher.FindAllStringSubmatch(m[2], -1) {
					if want[1] == "instance" {
						continue // the scraper's own
					}
					for _, value := range strings.Split(want[3], "|") {
						assert.True(t, has(exported[name], want[1], value), "%s: %s has no %s", p.Title, name, want[0])
					}
				}
			}
		}
	}
	for name := range exported {
		assert.Contains(t, slices.Collect(maps.Keys(shown)), family(name), "it isn't on the dashboard")
	}
}

// family is a metric's name without a histogram's endings.
func family(name string) string {
	for _, end := range []string{"_bucket", "_count", "_sum"} {
		name = strings.TrimSuffix(name, end)
	}
	return name
}
