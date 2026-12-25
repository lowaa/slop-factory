// Package settings is what one machine's gates agree on: its budget, the
// defaults, and where the ledger and the log are.
package settings

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
)

// Settings is the environment's values, else the config file's, else the
// defaults for the machine.
type Settings struct {
	Rules   queue.Rules
	Default queue.Need // for a run nothing is known about
	Cap     Cap
	Dir     string // what the ledger is under
	Log     string
	Urgent  bool
}

// Cap is how far past its reservation a run's memory may go.
type Cap struct {
	Factor float64 // 0 is no limit
	MinGB  float64
}

// Of is the limit for a run that reserved memGB. It is never more than the
// budget, which the reservation is within.
func (c *Cap) Of(memGB, budgetGB float64) float64 {
	return min(max(memGB*c.Factor, c.MinGB), budgetGB)
}

// Machine is where the settings come from.
type Machine struct {
	Getenv func(string) string
	Home   string
	CPUs   int
	MemGB  float64 // 0 where it isn't known
}

// number is a setting's place, and whether it may be 0.
type number struct {
	value  *float64
	zeroOK bool
}

// Load reads the settings. A wrong one is an error, not a warning: gates that
// disagree about the budget would overfill the machine.
func Load(m *Machine) (*Settings, error) {
	if m.Home == "" {
		// Each directory gate runs in would have a ledger of its own.
		return nil, errors.New("HOME isn't set")
	}
	s := &Settings{
		Dir: m.or("GATE_DIR", filepath.Join(m.Home, ".cache")),
		Log: m.or("GATE_LOG", filepath.Join(m.Home, ".local", "state", "slop-gate", "runs.jsonl")),
	}
	// A run reserves its average use, and Go suites burst well above theirs.
	// With every core handed out, two of them starve each other and tests
	// with fixed deadlines fail.
	s.Rules.Budget = queue.Need{CPUs: float64(max(1, m.CPUs*4/5)), MemGB: 8}
	if m.MemGB > 0 {
		s.Rules.Budget.MemGB = max(1, math.Floor(m.MemGB*5/8))
	}
	s.Default = queue.Need{CPUs: 4, MemGB: 4}
	// Memory is learnt from the processes alone, so files on a tmpfs, such as
	// Go's build directories, come on top of the reservation.
	s.Cap = Cap{Factor: 3, MinGB: 8}
	pass, hold := 300.0, 600.0
	numbers := map[string]number{
		"cpus":             {value: &s.Rules.Budget.CPUs},
		"mem_gb":           {value: &s.Rules.Budget.MemGB},
		"default_cpus":     {value: &s.Default.CPUs},
		"default_mem_gb":   {value: &s.Default.MemGB},
		"mem_limit_factor": {value: &s.Cap.Factor, zeroOK: true},
		"mem_limit_min_gb": {value: &s.Cap.MinGB},
		"pass_seconds":     {value: &pass, zeroOK: true},
		"hold_seconds":     {value: &hold, zeroOK: true},
	}
	if err := m.readFile(numbers); err != nil {
		return nil, err
	}
	for key, n := range numbers {
		name := "GATE_" + strings.ToUpper(key)
		if v := m.Getenv(name); v != "" {
			if err := n.set(v); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	if s.Cap.Factor != 0 && s.Cap.Factor < 1 {
		return nil, errors.New("mem_limit_factor: a run may have what it reserved, so it is 1 or more, or 0 for no limit")
	}
	s.Rules.Pass, s.Rules.Hold = seconds(pass), seconds(hold)
	if v := m.Getenv("GATE_URGENT"); v != "" {
		urgent, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("GATE_URGENT: %q is neither 1 nor 0", v)
		}
		s.Urgent = urgent
	}
	return s, nil
}

func (m *Machine) or(name, fallback string) string {
	if v := m.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// readFile takes `key = value` lines, with # comments.
func (m *Machine) readFile(numbers map[string]number) error {
	// The XDG spec says to ignore a relative value. Gate stays
	// dependency-free, so it copies the rule instead of using go-service-kit.
	config := filepath.Join(m.Home, ".config")
	if v := m.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(v) {
		config = v
	}
	path := m.or("GATE_CONFIG", filepath.Join(config, "slop-gate", "config"))
	data, err := os.ReadFile(path) // #nosec G304 G703 -- the user's own config
	if errors.Is(err, fs.ErrNotExist) && m.Getenv("GATE_CONFIG") == "" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the config: %w", err)
	}
	lines := bufio.NewScanner(bytes.NewReader(data))
	for at := 1; lines.Scan(); at++ {
		line, _, _ := strings.Cut(lines.Text(), "#")
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		n, known := numbers[key]
		if !known {
			return fmt.Errorf("%s:%d: no setting is called %q", path, at, key)
		}
		if err := n.set(strings.TrimSpace(value)); err != nil {
			return fmt.Errorf("%s:%d: %s: %w", path, at, key, err)
		}
	}
	return lines.Err()
}

func (n number) set(text string) error {
	v, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || (v == 0 && !n.zeroOK) {
		return fmt.Errorf("%q isn't a number it can be", text)
	}
	*n.value = v
	return nil
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
