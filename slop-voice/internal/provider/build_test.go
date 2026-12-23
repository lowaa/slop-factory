package provider_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/modeltest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// here is a machine with installed models and one graphics card.
type here struct {
	dir     string
	server  *modeltest.Server
	engine  *modeltest.Engine
	builder *provider.Builder
	models  *config.Catalogue
}

const cardAddress = "0000:03:00.0"

func newHere(t *testing.T) *here {
	t.Helper()
	sys := t.TempDir()
	at := filepath.Join(sys, "devices", cardAddress)
	require.NoError(t, os.MkdirAll(filepath.Join(at, "drm", "renderD128"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(sys, "class", "drm", "card1"), 0o700))
	require.NoError(t, os.Symlink(at, filepath.Join(sys, "class", "drm", "card1", "device")))
	h := &here{dir: t.TempDir(), server: modeltest.NewServer(t), engine: &modeltest.Engine{}}
	h.builder = &provider.Builder{
		Registry: h.engine.Registry(), Models: models.New(&models.Options{Dir: h.dir}), Cards: &devices.Finder{Sys: sys},
	}
	h.models = modeltest.Catalogue(h.server.Model("ears", config.Transcription, "ears"))
	return h
}

func (h *here) config(t *testing.T, profile string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte("selected: {transcription: p}\ntranscription: {p: {adapter: test-engine, model: ears, "+profile+"}}"),
		&config.Source{Adapters: h.builder.Registry.Infos(), Catalogue: h.models})
	require.NoError(t, err)
	return c
}

func (h *here) build(t *testing.T, profile string, before *provider.Set) *provider.Entry {
	t.Helper()
	set, err := h.builder.Build(t.Context(), h.config(t, profile), before)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, set.Close()) })
	return set.Entries()[0]
}

func TestAnEngineGetsTheCheckedModelAndTheCard(t *testing.T) {
	t.Parallel()
	h := newHere(t)
	modeltest.Install(t, h.builder.Models, h.models.Models["ears"])
	var got []*provider.Local
	h.engine.OnLoad = func(_ context.Context, l *provider.Local) error { got = append(got, l); return nil }
	for _, device := range []string{"cpu", "gpu", "gpu:0"} {
		require.NoError(t, h.build(t, "device: '"+device+"'", nil).Err)
	}
	require.Len(t, got, 3)
	assert.Empty(t, got[0].Card)
	assert.Equal(t, cardAddress, got[1].Card)
	assert.Equal(t, cardAddress, got[2].Card)
	assert.FileExists(t, filepath.Join(got[0].Dir, modeltest.Weights))
}

func TestWhyAnInstalledModelCantBeUsed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		device string
		before func(t *testing.T, h *here)
		want   provider.Reason
		loaded bool
	}{
		"not installed": {want: provider.ReasonModelNotInstalled, before: func(t *testing.T, h *here) {
			require.NoError(t, h.builder.Models.Remove("ears"))
		}},
		"damaged": {want: provider.ReasonModelDamaged, before: func(t *testing.T, h *here) {
			modeltest.Damage(t, h.dir, h.models.Models["ears"])
		}},
		"no such card": {device: "gpu:1", want: provider.ReasonDeviceUnavailable},
		// It asked for a card and quietly got the CPU, or another card.
		"runs elsewhere": {device: "gpu", want: provider.ReasonDeviceUnavailable, loaded: true, before: func(_ *testing.T, h *here) {
			h.engine.Elsewhere = "0000:12:00.0"
		}},
		"panics": {want: provider.ReasonInternal, before: func(_ *testing.T, h *here) {
			h.engine.OnLoad = func(context.Context, *provider.Local) error { panic(private) }
		}},
		"fails": {want: provider.ReasonInternal, before: func(_ *testing.T, h *here) {
			h.engine.OnLoad = func(context.Context, *provider.Local) error { return errors.New(private) }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHere(t)
			modeltest.Install(t, h.builder.Models, h.models.Models["ears"])
			if tc.before != nil {
				tc.before(t, h)
			}
			if tc.device == "" {
				tc.device = "cpu"
			}
			e := h.build(t, "device: '"+tc.device+"'", nil)
			require.Error(t, e.Err)
			assert.Equal(t, tc.want, provider.ReasonOf(e.Err))
			assert.NotContains(t, e.Err.Error(), private)
			assert.Zero(t, h.engine.Open("ears"))
			assert.Equal(t, tc.loaded, h.engine.Loads("ears") > 0)
			if tc.want != provider.ReasonModelNotInstalled {
				require.NoError(t, h.builder.Models.Remove("ears"), "it isn't held in use")
			}
		})
	}
}

func TestAnEngineMustSayWhereItRuns(t *testing.T) {
	t.Parallel()
	h := newHere(t)
	modeltest.Install(t, h.builder.Models, h.models.Models["ears"])
	mute := &engine{}
	h.builder.Registry[modeltest.Adapter].Load = func(context.Context, *provider.Local) (provider.Provider, error) { return mute, nil }
	_, err := h.builder.Build(t.Context(), h.config(t, ""), nil)
	require.ErrorContains(t, err, "doesn't say where it runs")
	assert.Equal(t, 1, mute.closed)
}

func TestWhatIsLoadedAgain(t *testing.T) {
	t.Parallel()
	h := newHere(t)
	modeltest.Install(t, h.builder.Models, h.models.Models["ears"])
	first, err := h.builder.Build(t.Context(), h.config(t, ""), nil)
	require.NoError(t, err)

	same := h.build(t, "", first)
	assert.True(t, same.Kept)
	assert.Same(t, first.Entries()[0].Provider, same.Provider)
	assert.Equal(t, 1, h.engine.Loads("ears"))

	assert.False(t, h.build(t, "timeout: 1m", first).Kept, "another setting")
	assert.False(t, h.build(t, "device: gpu", first).Kept, "another device")

	h.models.Models["ears"] = h.server.Model("ears", config.Transcription, "better ears")
	assert.True(t, h.build(t, "", first).Kept, "a newer version that isn't installed")
	modeltest.Install(t, h.builder.Models, h.models.Models["ears"])
	assert.False(t, h.build(t, "", first).Kept, "a newer version that is")
	assert.Equal(t, 1, h.engine.Loads("better ears"))
	require.NoError(t, first.Close())
	assert.Equal(t, 3, h.engine.Open("ears"), "the sets that kept the first still have it")
}

// The key is no part of the config, but a new one needs a new provider.
func TestAnEditedCredentialIsAChange(t *testing.T) {
	t.Parallel()
	key := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(key, []byte("one"), 0o600))
	built := 0
	r := provider.Registry{"remote": {
		Info: config.AdapterInfo{Kinds: config.Kinds()},
		New:  func(context.Context, *config.Profile) (provider.Provider, error) { built++; return &engine{}, nil },
	}}
	c, err := config.Parse([]byte(fmt.Sprintf(`
selected: {transcription: p}
transcription: {p: {adapter: remote, model: m, endpoint: "http://127.0.0.1:1", credential_file: %s}}`, key)), &config.Source{Adapters: r.Infos()})
	require.NoError(t, err)
	b := &provider.Builder{Registry: r}
	first, err := b.Build(t.Context(), c, nil)
	require.NoError(t, err)
	second, err := b.Build(t.Context(), c, first)
	require.NoError(t, err)
	assert.Equal(t, 1, built)
	require.NoError(t, os.Chtimes(key, time.Time{}, time.Unix(1, 0)))
	_, err = b.Build(t.Context(), c, second)
	require.NoError(t, err)
	assert.Equal(t, 2, built)
	require.NoError(t, os.Remove(key))
	_, err = b.Build(t.Context(), c, second)
	require.NoError(t, err)
	assert.Equal(t, 3, built)
}

func TestASetStaysOpenWhileItIsUsed(t *testing.T) {
	t.Parallel()
	f := &factory{}
	r := f.registry()
	set, err := (&provider.Builder{Registry: r}).Build(t.Context(), parse(t, r, "say"), nil)
	require.NoError(t, err)
	var from provider.Source = set
	used, err := from.Acquire()
	require.NoError(t, err)
	require.NoError(t, set.Close())
	require.NoError(t, set.Close(), "again does nothing")
	assert.Zero(t, f.built[0].closed)
	used.Release()
	assertAllClosed(t, f, 4)
	_, err = set.Acquire()
	require.ErrorIs(t, err, provider.ErrRetired)
}
