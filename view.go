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
	screen                        tcell.Screen
	cluster                       string
	started                       time.Time
	rows                          []*workProgress
	selected, top, listPage       int
	logFocus, expanded, canceling bool
	source, logTop, logPage       int
	lines                         []string
	stop, done                    chan struct{}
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
	v := &runView{screen: screen, cluster: cluster, started: time.Now(), source: -1, logTop: -1}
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
	switch key {
	case tcell.KeyTab, tcell.KeyBacktab:
		v.logFocus, v.expanded = !v.logFocus, false
	case tcell.KeyEnter:
		v.logFocus, v.expanded = true, !v.expanded
	case tcell.KeyEscape:
		v.logFocus, v.expanded = false, false
		v.source, v.logTop = -1, -1
	case tcell.KeyRight, tcell.KeyLeft:
		row := v.rows[v.selected].snapshot()
		if n := len(row.logs); n > 0 {
			step := 1
			if key == tcell.KeyLeft {
				step = -1
			}
			v.source = (v.logIndex(row) + n + step) % n
			v.logTop = -1
		}
	default:
		if v.logFocus {
			v.scrollLog(key)
		} else {
			v.moveSelection(key)
		}
	}
}

func (v *runView) moveSelection(key tcell.Key) {
	old, n := v.selected, len(v.rows)
	switch key {
	case tcell.KeyDown:
		v.selected = (old + 1) % n
	case tcell.KeyUp:
		v.selected = (old + n - 1) % n
	case tcell.KeyPgUp:
		v.selected = max(0, old-v.listPage)
		v.top = max(0, v.top-v.listPage)
	case tcell.KeyPgDn:
		v.selected = min(n-1, old+v.listPage)
		v.top += v.listPage
	case tcell.KeyHome:
		v.selected = 0
	case tcell.KeyEnd:
		v.selected = n - 1
	}
	if old != v.selected {
		v.source, v.logTop = -1, -1
	}
}

// A negative logTop follows the live tail. Scrolling back pins the source
// and the displayed lines until the reader reaches the bottom again.
func (v *runView) scrollLog(key tcell.Key) {
	last := max(0, len(v.lines)-v.logPage)
	top := min(v.logTop, last)
	if top < 0 {
		top = last
	}
	switch key {
	case tcell.KeyUp:
		top--
	case tcell.KeyDown:
		top++
	case tcell.KeyPgUp:
		top -= max(1, v.logPage-1)
	case tcell.KeyPgDn:
		top += max(1, v.logPage-1)
	case tcell.KeyHome:
		top = 0
	case tcell.KeyEnd:
		top = last
	default:
		return
	}
	if last == 0 || top >= last {
		v.logTop = -1
		return
	}
	if v.logTop < 0 {
		v.source = v.logIndex(v.rows[v.selected].snapshot())
	}
	v.logTop = max(0, top)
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
		// Truncate counts graphemes, but we place the runes individually.
		if n > width {
			break
		}
		if n > 0 {
			v.screen.SetContent(x, y, r, nil, style)
			x += n
			width -= n
		}
	}
}

func (v *runView) scrollbar(x, y, height, total, top int) {
	if height >= total {
		return
	}
	thumb := max(1, height*height/total)
	// Map the first and last scroll positions to the ends of the track.
	travel := total - height
	offset := (top*(height-thumb) + travel/2) / travel
	for i := range height {
		r, style := '│', muted
		if i >= offset && i < offset+thumb {
			r, style = '█', accent
		}
		v.screen.SetContent(x, y+i, r, nil, style)
	}
}

func (v *runView) divider(y, width int, name string, focused bool) {
	v.put(0, y, width, muted, strings.Repeat("─", width))
	label, style := "   "+name+" ", muted
	if focused {
		label, style = " › "+name+" ", highlight
	}
	v.put(1, y, width-2, style, label)
}

func (v *runView) render(now time.Time) {
	w, h := v.screen.Size()
	v.screen.Clear()
	// A write outside tcell can scroll the entire terminal. Unlocking marks
	// even unchanged spaces dirty, so Show erases any displaced text.
	v.screen.LockRegion(0, 0, w, h, false)
	defer v.screen.Show()
	if w < 42 || h < 10 {
		v.put(0, 0, w, normal, "Peira · enlarge terminal (42×10)")
		return
	}
	v.put(1, 0, 8, accent, "PEIRA")
	v.put(9, 0, w-20, normal.Bold(true), v.cluster)
	v.put(w-9, 0, 9, accent, elapsed(v.started, time.Time{}, now))
	// Leave room for the log title, a diagnostic, one log line and the footer.
	v.listPage = min(len(v.rows), (h-4)/2, h-8)
	v.top = max(v.selected-v.listPage+1, min(v.top, v.selected, len(v.rows)-v.listPage))
	top, limit := v.top, v.listPage
	if v.expanded {
		top, limit = v.selected, 1
	}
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
		if i < top || i >= top+limit {
			continue
		}
		y := 3 + i - top
		nameStyle := normal
		if i == v.selected {
			nameStyle = highlight
			v.put(0, y, 2, accent, "›")
		}
		v.put(2, y, w-30, nameStyle, s.name)
		v.put(w-27, y, 18, style, label)
		v.put(w-9, y, 8, normal, elapsed(s.started, s.stopped, now))
	}
	if !v.expanded {
		v.scrollbar(w-1, 3, limit, len(v.rows), top)
	}
	totals := fmt.Sprintf("%d/%d done  %d active  %d queued", done, len(v.rows), active, len(v.rows)-done-active)
	if failed > 0 {
		totals += fmt.Sprintf("  %d failed", failed)
	}
	if v.canceling {
		totals = "Cancelling · waiting for cleanup"
	}
	v.put(1, 1, w-2, normal, totals)
	v.divider(2, w, "Workloads", !v.logFocus)
	position := fmt.Sprintf(" %d/%d ", v.selected+1, len(v.rows))
	v.put(w-len(position)-1, 2, len(position), accent, position)
	row := v.rows[v.selected].snapshot()
	y := 4 + limit
	v.divider(y-1, w, "Logs", v.logFocus)
	if v.logTop >= 0 {
		v.put(w-9, y-1, 8, accent, " Paused ")
	}
	title := row.name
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
	v.logPage = h - y - 1
	if v.logTop < 0 {
		v.lines = nil
		if source != nil {
			v.lines = logLines(source.text(), w-2)
		}
	}
	if len(v.lines) == 0 {
		v.put(1, y, w-2, muted, "No log output")
	}
	start := max(0, len(v.lines)-v.logPage)
	if v.logTop >= 0 {
		// Keep the paused position when zooming or resizing temporarily shows more lines.
		start = min(v.logTop, start)
	}
	v.scrollbar(w-1, y, v.logPage, len(v.lines), start)
	for _, line := range v.lines[start:min(len(v.lines), start+v.logPage)] {
		v.put(1, y, w-2, normal, line)
		y++
	}
	hint, zoom := "Tab logs  ↑↓ PgUp/Dn select", "  Enter zoom"
	if v.logFocus {
		hint = "Tab list  ↑↓ PgUp/Dn scroll  End follow"
	}
	if v.expanded {
		zoom = "  Esc back"
	}
	for _, more := range []string{zoom, "  ←→ source", "  ^C cancel"} {
		if runewidth.StringWidth(hint+more) <= w-2 {
			hint += more
		}
	}
	v.put(1, h-1, w-2, muted, hint)
}
