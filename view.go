package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
	"golang.org/x/term"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
)

// The scheduler updates one row per configured workload. Rendering never holds
// a workload lock during terminal I/O.
type workProgress struct {
	client *coreclient.CoreV1Client
	mu     sync.Mutex
	state  workState
}

type workState struct {
	logs                         []*viewLog
	current                      int
	name, phase, outcome, detail string
	started, stopped             time.Time
}

func (p *workProgress) snapshot() workState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

func (p *workProgress) phase(name string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state.started.IsZero() {
		p.state.started = time.Now()
	}
	p.state.phase = name
}

func (p *workProgress) diagnostic(message string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.detail = strings.TrimSpace(message)
}

func (p *workProgress) result(status string, err error, cleanup bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.outcome = status
	if err != nil {
		p.state.detail = err.Error()
	}
	if cleanup {
		p.state.phase = "cleaning up"
	} else {
		p.state.stopped = time.Now()
	}
}

func (p *workProgress) finished(err error) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.stopped = time.Now()
	if err != nil {
		p.state.outcome = "ERROR"
		p.state.detail = "cleanup: " + err.Error()
	}
}

func elapsed(start, stop, now time.Time) string {
	if start.IsZero() {
		return "—"
	}
	if stop.IsZero() {
		stop = now
	}
	seconds := max(0, int(stop.Sub(start).Seconds()))
	return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
}

type runView struct {
	screen              tcell.Screen
	cluster             string
	started             time.Time
	rows                []*workProgress
	selected, top       int
	expanded, canceling bool
	source              int
	lines               []string
	scroll, page        int
	stop, done          chan struct{}
}

func openView(output io.Writer, api cluster, tests []testConfig) (*runView, error) {
	out, ok := output.(*os.File)
	if !ok || !term.IsTerminal(int(out.Fd())) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil, errors.New("--ui requires a terminal on stdin and stdout. Omit --ui for plain output")
	}
	client, err := coreclient.NewForConfig(api.rest)
	if err != nil {
		return nil, err
	}
	screen, err := tcell.NewScreen()
	if err != nil {
		return nil, fmt.Errorf("open terminal: %w", err)
	}
	view, err := initView(screen, api.context, tests)
	if err != nil {
		return nil, err
	}
	for _, row := range view.rows {
		row.client = client
	}
	return view, nil
}

func initView(screen tcell.Screen, cluster string, tests []testConfig) (*runView, error) {
	if err := screen.Init(); err != nil {
		return nil, fmt.Errorf("initialize terminal: %w", err)
	}
	v := &runView{screen: screen, cluster: cluster, started: time.Now(), source: -1}
	for i := range tests {
		p := &workProgress{state: workState{name: tests[i].Name, phase: "queued"}}
		tests[i].progress = p
		v.rows = append(v.rows, p)
	}
	return v, nil
}

func (v *runView) start(cancel context.CancelFunc) {
	v.stop, v.done = make(chan struct{}), make(chan struct{})
	events := make(chan tcell.Event)
	go v.screen.ChannelEvents(events, v.stop)
	go func() {
		defer close(v.done)
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			v.render(time.Now())
			select {
			case <-v.stop:
				return
			case <-tick.C:
			case event, ok := <-events:
				if !ok {
					return
				}
				switch ev := event.(type) {
				case *tcell.EventKey:
					if ev.Key() == tcell.KeyCtrlC {
						v.canceling = true
						cancel()
					} else {
						v.key(ev.Key())
					}
				case *tcell.EventResize:
					v.screen.Sync()
				}
			}
		}
	}()
}

func (v *runView) close() {
	if v.screen == nil {
		return
	}
	if v.stop != nil {
		close(v.stop)
		<-v.done
	}
	v.screen.Fini()
	v.screen = nil
}

func (v *runView) key(key tcell.Key) {
	row := v.rows[v.selected].snapshot()
	switch key {
	case tcell.KeyTab, tcell.KeyDown:
		v.selected = (v.selected + 1) % len(v.rows)
	case tcell.KeyBacktab, tcell.KeyUp:
		v.selected = (v.selected + len(v.rows) - 1) % len(v.rows)
	case tcell.KeyRight, tcell.KeyLeft:
		if n := len(row.logs); n > 0 {
			step := 1
			if key == tcell.KeyLeft {
				step = -1
			}
			v.source = (v.logIndex(row) + n + step) % n
			v.scroll = 0
		}
		return
	case tcell.KeyPgUp, tcell.KeyHome:
		if v.scroll == 0 && len(row.logs) > 0 {
			v.source = v.logIndex(row)
		}
		v.scroll = min(max(0, len(v.lines)-v.page), v.scroll+max(1, v.page-1))
		if key == tcell.KeyHome {
			v.scroll = max(0, len(v.lines)-v.page)
		}
		return
	case tcell.KeyPgDn:
		v.scroll = max(0, v.scroll-max(1, v.page-1))
		return
	case tcell.KeyEnd:
		v.scroll = 0
		return
	case tcell.KeyEnter:
		v.expanded = !v.expanded
		return
	case tcell.KeyEscape:
		v.expanded = false
	default:
		return
	}
	v.source, v.scroll = -1, 0
}

func (v *runView) logIndex(row workState) int {
	if v.source < 0 {
		return row.current
	}
	return v.source
}

func (v *runView) summary(w io.Writer, report ctrfReport) {
	now := time.Now()
	for _, row := range v.rows {
		s := row.snapshot()
		fmt.Fprintf(w, "%-8s %6s  %s\n", s.outcome, elapsed(s.started, s.stopped, now), displayText(s.name))
		if s.detail != "" && s.outcome != "ERROR" && s.outcome != "BLOCKED" {
			fmt.Fprintln(w, displayText(s.detail))
		}
	}
	for _, err := range report.Results.Errors {
		label := err.Extra["workload"]
		if label == nil {
			label = err.Extra["stage"]
		}
		fmt.Fprintf(w, "ERROR     %s  %s\n", displayText(fmt.Sprint(label)), displayText(err.Message))
	}
}

var (
	normal    = tcell.StyleDefault
	muted     = normal.Foreground(tcell.ColorGray)
	accent    = normal.Foreground(tcell.ColorTeal).Bold(true)
	good      = normal.Foreground(tcell.ColorGreen)
	bad       = normal.Foreground(tcell.ColorIndianRed).Bold(true)
	highlight = normal.Foreground(tcell.ColorWhite).Background(tcell.ColorDarkSlateGray).Bold(true)
)

func displayText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func (v *runView) put(x, y, width int, style tcell.Style, s string) {
	if width <= 0 {
		return
	}
	s = runewidth.Truncate(displayText(s), width, "…")
	for _, r := range s {
		n := runewidth.RuneWidth(r)
		if n > 0 {
			v.screen.SetContent(x, y, r, nil, style)
			x += n
		}
	}
}

func (v *runView) render(now time.Time) {
	w, h := v.screen.Size()
	v.screen.Clear()
	defer v.screen.Show()
	if w < 42 || h < 10 {
		v.put(0, 0, w, normal, "Peira · enlarge terminal (42×10)")
		return
	}
	v.put(1, 0, 8, accent, "PEIRA")
	v.put(9, 0, w-20, normal.Bold(true), v.cluster)
	v.put(w-9, 0, 9, accent, elapsed(v.started, time.Time{}, now))
	limit := min(len(v.rows), max(1, (h-4)/2))
	if v.expanded {
		limit = 1
	}
	v.top = max(v.selected-limit+1, min(v.top, v.selected, len(v.rows)-limit))
	var done, active, failed int
	for i, p := range v.rows {
		s := p.snapshot()
		label, style := s.phase, accent
		switch {
		case !s.stopped.IsZero():
			done++
			label, style = s.outcome, muted
		case s.started.IsZero():
			style = muted
		default:
			active++
			if s.outcome != "" {
				label = s.outcome + " · cleanup"
			} else if s.detail != "" {
				label, style = "live failure", bad
			}
		}
		switch s.outcome {
		case "FAIL", "ERROR", "BLOCKED":
			failed++
			style = bad
		case "PASS":
			style = good
		}
		if i < v.top || i >= v.top+limit {
			continue
		}
		y := 3 + i - v.top
		nameStyle := normal
		if i == v.selected {
			nameStyle = highlight
			v.put(0, y, 2, accent, "›")
		}
		v.put(2, y, w-30, nameStyle, s.name)
		v.put(w-27, y, 18, style, label)
		v.put(w-9, y, 9, normal, elapsed(s.started, s.stopped, now))
	}
	totals := fmt.Sprintf("%d/%d done  %d active  %d queued", done, len(v.rows), active, len(v.rows)-done-active)
	if failed > 0 {
		totals += fmt.Sprintf("  %d failed", failed)
	}
	if v.canceling {
		totals = "Cancelling · waiting for cleanup"
	}
	v.put(1, 1, w-2, normal, totals)
	v.put(0, 2, w, muted, strings.Repeat("─", w))
	row := v.rows[v.selected].snapshot()
	y := 4 + limit
	v.put(0, y-1, w, muted, strings.Repeat("─", w))
	title := fmt.Sprintf("%d/%d  %s", v.selected+1, len(v.rows), row.name)
	var source *viewLog
	if n := len(row.logs); n > 0 {
		idx := v.logIndex(row)
		source = row.logs[idx]
		title = fmt.Sprintf("‹ %d/%d ›  %s   ·   %s", idx+1, n, source.label, title)
	}
	v.put(1, y, w-2, accent, title)
	y++
	if row.detail != "" {
		v.put(1, y, w-2, bad, row.detail)
		y++
	}
	v.page = max(1, h-y-1)
	if v.scroll == 0 {
		v.lines = nil
		if source != nil {
			v.lines = logLines(source.text(), w-2)
		}
	}
	if len(v.lines) == 0 {
		v.put(1, y, w-2, muted, "No log output")
	}
	end := len(v.lines) - v.scroll
	for _, line := range v.lines[max(0, end-v.page):end] {
		v.put(1, y, w-2, normal, line)
		y++
	}
	hint := "↑↓ work  ←→ log  Enter zoom  PgUp/Dn scroll  End follow  ^C cancel"
	if v.scroll > 0 {
		hint = "Paused · PgUp/Dn scroll  End follow  ^C cancel"
	}
	v.put(1, h-1, w-2, muted, hint)
}
