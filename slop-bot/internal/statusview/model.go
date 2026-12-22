package statusview

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// SnapshotMsg carries a fresh GetStatus into the program.
type SnapshotMsg struct{ Status *api.Status }

// lapseMsg is a plan window's LapsesAt arriving. The feed only snapshots on
// daemon events, and an idle harness sends none, so without it the header
// would show a lapsed window as live until something else happened.
type lapseMsg struct{ at time.Time }

// Options configure a Model.
type Options struct {
	Clock clock.Clock
}

// Model is the read-only status table. It only paginates: no selection,
// sorting or filtering.
type Model struct {
	clock  clock.Clock
	status *api.Status
	width  int
	height int
	page   int
	// lapseAt is the lapse a timer is already set for; zero when none is.
	lapseAt time.Time
}

// New builds a Model; it shows a waiting line until the first snapshot.
func New(opts *Options) *Model {
	return &Model{clock: opts.Clock}
}

func (m *Model) Init() tea.Cmd { return nil }

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case SnapshotMsg:
		m.status = msg.Status
		cmd = m.awaitLapse()
	case lapseMsg:
		if msg.at.Equal(m.lapseAt) {
			m.lapseAt = time.Time{}
		}
		cmd = m.awaitLapse()
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "right", "pgdown":
			m.page++
		case "left", "pgup":
			m.page--
		}
	}
	m.page = min(max(m.page, 0), m.pages()-1)
	return m, cmd
}

// awaitLapse sets a timer for the snapshot's next window to lapse, unless
// one is already set for it or sooner: a timer can't be cancelled, so
// setting one per snapshot would park a goroutine per snapshot until a
// reset days away.
func (m *Model) awaitLapse() tea.Cmd {
	if m.status == nil {
		return nil
	}
	now := m.clock.Now()
	var next time.Time
	for i := range m.status.Limits {
		at := m.status.Limits[i].LapsesAt
		if at.After(now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	if next.IsZero() || (!m.lapseAt.IsZero() && !next.Before(m.lapseAt)) {
		return nil
	}
	m.lapseAt = next
	c := m.clock
	return func() tea.Msg {
		<-c.After(next.Sub(c.Now()))
		return lapseMsg{at: next}
	}
}

// Page is the current zero-based page.
func (m *Model) Page() int { return m.page }

// Pages is how many pages the current snapshot needs, at least one.
func (m *Model) Pages() int { return m.pages() }

// Rows are the current page's cells, sorted by ticket id.
func (m *Model) Rows() [][]string {
	all := m.allRows()
	lo := min(m.page*m.pageSize(), len(all))
	hi := min(lo+m.pageSize(), len(all))
	return all[lo:hi]
}

// chrome is the lines that aren't table rows: the header line, the
// table's column header and the footer.
const chrome = 3

func (m *Model) pageSize() int {
	lines := chrome
	lines += len(m.banners())
	return max(m.height-lines, 1)
}

// banners are the lines above the header: the host's state while it is out
// of service, and the tickets while they can't be read.
func (m *Model) banners() []string {
	if m.status == nil {
		return nil
	}
	now := m.clock.Now()
	return slices.DeleteFunc([]string{Host(m.status.Host, now), TicketsAway(m.status, now)}, func(s string) bool { return s == "" })
}

func (m *Model) pages() int {
	n := 0
	if m.status != nil {
		n = len(m.status.Agents)
	}
	return max((n+m.pageSize()-1)/m.pageSize(), 1)
}

func (m *Model) allRows() [][]string {
	if m.status == nil {
		return nil
	}
	// The times are as of the last snapshot: the TUI never polls, so they
	// can read stale until something happens.
	return Rows(m.status, m.clock.Now())
}

func (m *Model) View() tea.View {
	if m.status == nil {
		return tea.NewView("waiting for the daemon's status...")
	}
	rows := m.Rows()
	avail := m.width - 2*len(Columns)
	if m.width == 0 {
		avail = 1 << 20 // no size yet: don't squeeze
	}
	cols := fitColumns(Columns, m.allRows(), avail)
	tcols := make([]table.Column, len(cols))
	for i, w := range cols {
		tcols[i] = table.Column{Title: Columns[i], Width: w}
	}
	styles := table.DefaultStyles()
	// Read-only: nothing is selected, so nothing is highlighted.
	styles.Selected = lipgloss.NewStyle()
	trows := make([]table.Row, len(rows))
	for i, r := range rows {
		trows[i] = r
	}
	// The viewport is clipped to its width, and its height excludes the column header.
	t := table.New(table.WithColumns(tcols), table.WithRows(trows), table.WithStyles(styles),
		table.WithWidth(sum(cols)+2*len(cols)), table.WithHeight(m.pageSize()+1), table.WithFocused(false))
	footer := fmt.Sprintf("page %d/%d  ←/→ page  q quit", m.page+1, m.pages())
	lines := append(m.banners(), m.headerLine(), t.View(), footer)
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	return v
}

func (m *Model) headerLine() string {
	return Summary(m.status) + " | " + Plan(m.status, m.clock.Now())
}
