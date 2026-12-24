package cli_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adminpb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/admin/v1"
	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/adminapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
)

const (
	adminKey = "0123456789abcdef0123456789abcdef"
	desk     = "https://desk.example.test"
)

func keyFile(t *testing.T, key string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(path, []byte(key), 0o600))
	return path
}

// sent adds headers to every request.
type sent map[string]string

func (s sent) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for name, value := range s {
		r.Header.Set(name, value)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (r *running) client(headers sent) *connect.Client {
	return connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: headers}, "http://"+r.address,
		connecthttp.WithCodecs(connectproto.NewBinaryCodec())))
}

// The API and the commands are two ways to the same service and files.
func TestAdministeringARunningService(t *testing.T) {
	s := newShop(t)
	s.must("model", "install", "basic")
	access := fmt.Sprintf("allowed_origins: ['%s']\nadmin_secret_file: %s\n", desk, keyFile(t, adminKey))
	r := serve(t, s.o, access+fmt.Sprintf(wants, "hear"))
	s.config, s.o.Listen = r.config, r.address
	admin := adminpb.NewAdminServiceClient(r.client(sent{"Origin": desk, adminapi.SecretHeader: adminKey}))
	finished := func(started *adminpb.Job, err error) *adminpb.Job {
		t.Helper()
		require.NoError(t, err)
		var now *adminpb.Job
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			res, err := admin.GetJob(t.Context(), &adminpb.GetJobRequest{Id: started.GetId()})
			assert.NoError(c, err)
			now = res.GetJob()
			assert.NotEqual(c, adminpb.JobState_JOB_STATE_RUNNING, now.GetState())
		}, waitFor, tick)
		return now
	}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		res, err := admin.GetHealth(t.Context(), &adminpb.GetHealthRequest{})
		assert.NoError(c, err)
		assert.True(c, res.GetReady())
	}, waitFor, tick)

	install, err := admin.InstallModels(t.Context(), &adminpb.InstallModelsRequest{RequestId: "1", Names: []string{"big-ears"}})
	assert.Equal(t, adminpb.JobState_JOB_STATE_SUCCEEDED, finished(install.GetJob(), err).GetState())
	assert.Contains(t, s.must("model", "verify"), "big-ears: intact")
	assert.Zero(t, s.engine.Loads("big-ears"))
	s.configure(access + "log_level: debug\n" + fmt.Sprintf(wants, "better"))
	reload, err := admin.ReloadConfiguration(t.Context(), &adminpb.ReloadConfigurationRequest{RequestId: "2"})
	done := finished(reload.GetJob(), err)
	assert.Equal(t, adminpb.JobState_JOB_STATE_SUCCEEDED, done.GetState())
	assert.Empty(t, done.GetReload().GetNeedsRestart())
	assert.Equal(t, 1, s.engine.Open("big-ears"))

	_, err = pb.NewVoiceServiceClient(r.client(sent{"Origin": desk})).GetReadiness(t.Context(), &pb.GetReadinessRequest{})
	require.NoError(t, err, "talking still needs no key")
	r.stop()
	require.NoError(t, <-r.done)
	assert.NotContains(t, r.text(), adminKey)
}

func TestNeitherKeyDoesForTheOther(t *testing.T) {
	const voiceKey = "abcdef0123456789abcdef0123456789"
	r := serve(t, &cli.Options{}, fmt.Sprintf("allowed_origins: ['%s']\nadmin_secret_file: %s\nsecret_file: %s\n", desk, keyFile(t, adminKey), keyFile(t, voiceKey)))
	for _, tc := range []struct {
		voice, admin string
		talks, runs  bool
	}{
		{voice: voiceKey, admin: adminKey, talks: true, runs: true}, {voice: voiceKey, admin: voiceKey, talks: true},
		{voice: adminKey, admin: adminKey, runs: true}, {voice: adminKey, admin: voiceKey}, {},
	} {
		with := r.client(sent{"Origin": desk, voiceapi.SecretHeader: tc.voice, adminapi.SecretHeader: tc.admin})
		_, err := pb.NewVoiceServiceClient(with).GetReadiness(t.Context(), &pb.GetReadinessRequest{})
		assert.Equal(t, tc.talks, err == nil, "talks: %v", err)
		_, err = adminpb.NewAdminServiceClient(with).GetConfiguration(t.Context(), &adminpb.GetConfigurationRequest{})
		assert.Equal(t, tc.runs, err == nil, "administers: %v", err)
	}
	r.stop()
	require.NoError(t, <-r.done)
}

func TestWithoutAnAdminKeyNobodyAdministers(t *testing.T) {
	r := serve(t, &cli.Options{}, "allowed_origins: ['"+desk+"']\n")
	for _, key := range []string{"", adminKey} {
		_, err := adminpb.NewAdminServiceClient(r.client(sent{"Origin": desk, adminapi.SecretHeader: key})).
			GetHealth(t.Context(), &adminpb.GetHealthRequest{})
		assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
	}
	r.stop()
	require.NoError(t, <-r.done)
}

func TestAnAdminKeyThatWontDoStopsTheService(t *testing.T) {
	open := keyFile(t, adminKey)
	require.NoError(t, os.Chmod(open, 0o644)) // #nosec G302 -- that is what is wrong with it
	for name, tc := range map[string]struct{ yaml, want string }{
		"missing":            {"admin_secret_file: none", "admin_secret_file: open"},
		"readable by others": {"admin_secret_file: " + open, "isn't private"},
		"short":              {"admin_secret_file: " + keyFile(t, adminKey[1:]), "at least 32 characters"},
		"the voice's too": {
			"admin_secret_file: " + keyFile(t, adminKey) + "\nsecret_file: " + keyFile(t, adminKey+"\n"), "the same as secret_file",
		},
		"the voice's own file": {"admin_secret_file: a\nsecret_file: ./a", "a file of its own"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), waitFor) // one that starts goes on until it is stopped
		_, err := run(ctx, &cli.Options{Listen: "127.0.0.1:0"}, "serve", "--config", write(t, tc.yaml))
		cancel()
		require.ErrorContains(t, err, tc.want, name)
		assert.False(t, strings.Contains(err.Error(), adminKey[1:]), name)
	}
}
