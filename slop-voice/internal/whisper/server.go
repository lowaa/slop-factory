package whisper

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
)

var errFailed = errors.New("whisper: the engine couldn't do it")

const (
	// askAgain is how often to ask whether the model is loaded.
	askAgain = 20 * time.Millisecond
	// enough threads for speech. More take turns with whatever else runs.
	maxThreads = 8
)

// starter starts servers of one model on one card, or on the CPU.
type starter struct {
	placed.Options
	dir, model, card string
	started          int
}

// server is one run of the engine.
type server struct {
	*child.Process
	*placed.Loading
	client *http.Client
	stop   context.CancelFunc
}

// Done implements child.Instance.
func (s *server) Done() <-chan struct{} { return s.Process.Done() }

func (o *starter) start() (*server, error) {
	o.started++
	socket := filepath.Join(o.dir, strconv.Itoa(o.started)+".sock")
	threads := max(1, min(maxThreads, runtime.NumCPU()/2))
	run := &child.Options{
		Path: filepath.Join(o.Dir, Program),
		// Without what isn't speech: "[music]".
		Args: []string{"--host", socket, "--model", o.model, "--language", "en", "--suppress-nst", "--threads", strconv.Itoa(threads)},
		// No card can be seen but the one to use, so that it can't be another.
		Env: append([]string{"GGML_VK_VISIBLE_DEVICES="}, o.Env...),
	}
	if o.card == "" {
		run.Args = append(run.Args, "--no-gpu")
	} else {
		number, err := o.number()
		if err != nil {
			return nil, err
		}
		run.Env[0] += number
	}
	p, err := child.Start(run)
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &server{Process: p, Loading: placed.NewLoading(), stop: stop, client: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
	go s.Run(&placed.Place{Pid: p.Pid, Card: o.card, Proc: o.Proc}, func() error { return s.load(ctx) }, s.Stop)
	return s, nil
}

// load waits until the model is loaded.
func (s *server) load(ctx context.Context) error {
	tick := time.NewTicker(askAgain)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.Done():
			return errFailed
		case <-tick.C:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://whisper/health", nil)
		if err != nil {
			return err
		}
		res, err := s.client.Do(req)
		if err != nil {
			continue // it isn't listening yet
		}
		_ = res.Body.Close()
		if res.StatusCode == http.StatusOK {
			return nil
		}
	}
}

// Stop implements child.Instance.
func (s *server) Stop() {
	s.stop()
	s.Process.Stop()
	s.client.CloseIdleConnections()
}

// number is the card's among Vulkan's devices.
func (o *starter) number() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(o.Dir, cards)) // #nosec G204 -- our own
	cmd.Env = append([]string{}, o.Env...)
	out, err := cmd.Output()
	if errors.Is(err, os.ErrNotExist) {
		return "", child.ErrNotInstalled
	}
	if err != nil {
		return "", placed.ErrNoCard
	}
	for line := range strings.Lines(string(out)) {
		if number, address, _ := strings.Cut(strings.TrimSpace(line), " "); address == o.card {
			return number, nil
		}
	}
	return "", placed.ErrNoCard
}
