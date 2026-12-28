package metrics

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
)

// Roles are who uses the processor and the memory.
const (
	itself = "slop_voice"
	// passing is what ran and ended between two scrapes, as a summary's
	// harness does.
	passing = "ended"
	// clockTicks is USER_HZ, which is 100 on every Linux that Go runs on.
	clockTicks = 100
)

// engines are the programs that Slop Voice runs, by the name in /proc, which
// keeps 15 characters of it.
var engines = map[string]string{
	"slop-voice-onnx": "onnx",
	"whisper-server":  "whisper",
	"transcribe-host": "transcribe",
	"pi":              "summariser",
	"node":            "summariser",
}

var (
	cpuDesc       = prometheus.NewDesc("slop_voice_cpu_seconds_total", "Processor time used, by Slop Voice itself and what it runs.", []string{"process"}, nil)
	memoryDesc    = prometheus.NewDesc("slop_voice_resident_memory_bytes", "Memory in use, by Slop Voice itself and what it runs.", []string{"process"}, nil)
	gpuBusyDesc   = prometheus.NewDesc("slop_voice_gpu_busy_ratio", "How busy a graphics card is, from 0 to 1, whatever is using it.", []string{"card"}, nil)
	gpuMemoryDesc = prometheus.NewDesc("slop_voice_gpu_memory_used_bytes", "A graphics card's memory in use, whatever is using it.", []string{"card"}, nil)
	gpuTotalDesc  = prometheus.NewDesc("slop_voice_gpu_memory_total_bytes", "A graphics card's memory.", []string{"card"}, nil)
)

// resources looks at the machine at each scrape.
type resources struct {
	usage *usage
	cards *devices.Finder
}

// Describe implements prometheus.Collector.
func (*resources) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{cpuDesc, memoryDesc, gpuBusyDesc, gpuMemoryDesc, gpuTotalDesc} {
		ch <- d
	}
}

// Collect implements prometheus.Collector. What can't be read is left out:
// a 0 would look like an answer.
func (r *resources) Collect(ch chan<- prometheus.Metric) {
	cpu, memory := r.usage.now()
	for role, seconds := range cpu {
		ch <- prometheus.MustNewConstMetric(cpuDesc, prometheus.CounterValue, seconds, role)
	}
	for role, bytes := range memory {
		ch <- prometheus.MustNewConstMetric(memoryDesc, prometheus.GaugeValue, bytes, role)
	}
	if r.cards == nil {
		return
	}
	cards, err := r.cards.Cards()
	if err != nil {
		return
	}
	for _, c := range cards {
		number := strconv.Itoa(c.Number)
		if c.Busy != nil {
			ch <- prometheus.MustNewConstMetric(gpuBusyDesc, prometheus.GaugeValue, *c.Busy, number)
		}
		if c.InUse != nil {
			ch <- prometheus.MustNewConstMetric(gpuMemoryDesc, prometheus.GaugeValue, float64(*c.InUse), number)
		}
		if c.Memory > 0 {
			ch <- prometheus.MustNewConstMetric(gpuTotalDesc, prometheus.GaugeValue, float64(c.Memory), number)
		}
	}
}

// usage adds up what this process and its descendants use. An engine that has
// ended keeps its share: a counter never goes down.
type usage struct {
	proc string
	self int

	mu     sync.Mutex
	total  map[string]float64
	seen   map[identity]ticks
	reaped float64
}

// identity tells a process from a later one with the same number.
type identity struct {
	pid   int
	start string
}

type ticks struct {
	role string
	cpu  float64
}

// process is a line of /proc/<pid>/stat.
type process struct {
	identity
	name        string
	parent      int
	cpu, reaped float64 // in seconds; reaped is that of children that ended
	memory      float64 // in bytes
}

func newUsage(proc string) *usage {
	if proc == "" {
		proc = "/proc"
	}
	return &usage{proc: proc, self: os.Getpid(), total: map[string]float64{}, seen: map[identity]ticks{}}
}

func (u *usage) now() (cpu, memory map[string]float64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	family := u.family()
	memory = map[string]float64{}
	seen := map[identity]ticks{}
	for _, p := range family {
		role := u.role(p)
		u.total[role] += max(0, p.cpu-u.seen[p.identity].cpu)
		seen[p.identity] = ticks{role: role, cpu: p.cpu}
		memory[role] += p.memory
	}
	if len(family) > 0 {
		u.passed(family[0], seen)
		u.seen = seen
	}
	cpu = make(map[string]float64, len(u.total))
	for role, seconds := range u.total {
		cpu[role] = seconds
	}
	return cpu, memory
}

// passed counts what has ended since the last look, but for what was already
// counted while it ran.
func (u *usage) passed(self *process, seen map[identity]ticks) {
	ended := self.reaped - u.reaped
	u.reaped = self.reaped
	for id, was := range u.seen {
		if _, lives := seen[id]; !lives {
			ended -= was.cpu
		}
	}
	u.total[passing] += max(0, ended)
}

func (u *usage) role(p *process) string {
	if p.pid == u.self {
		return itself
	}
	if role, ok := engines[p.name]; ok {
		return role
	}
	return other
}

// family is this process, first, and all that descend from it.
func (u *usage) family() []*process {
	self := u.read(u.self)
	if self == nil {
		return nil
	}
	entries, err := os.ReadDir(u.proc)
	if err != nil {
		return []*process{self}
	}
	children := map[int][]*process{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == u.self {
			continue
		}
		if p := u.read(pid); p != nil {
			children[p.parent] = append(children[p.parent], p)
		}
	}
	family := []*process{self}
	for i := 0; i < len(family); i++ {
		family = append(family, children[family[i].pid]...)
	}
	return family
}

// read is a process, or nil for one that has just ended.
func (u *usage) read(pid int) *process {
	raw, err := os.ReadFile(filepath.Join(u.proc, strconv.Itoa(pid), "stat")) // #nosec G304 -- a number in procfs
	if err != nil {
		return nil
	}
	// The name is in brackets and may have some of its own.
	line := string(raw)
	open, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if open < 0 || end < open {
		return nil
	}
	// By proc(5) these are fields 3 and on.
	f := strings.Fields(line[end+1:])
	if len(f) < 22 {
		return nil
	}
	number := func(field int) float64 {
		n, _ := strconv.ParseFloat(f[field-3], 64)
		return n
	}
	return &process{
		identity: identity{pid: pid, start: f[22-3]},
		name:     line[open+1 : end], parent: int(number(4)),
		cpu: (number(14) + number(15)) / clockTicks, reaped: (number(16) + number(17)) / clockTicks,
		memory: number(24) * float64(os.Getpagesize()),
	}
}
