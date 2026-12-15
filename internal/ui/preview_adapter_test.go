package ui

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/remote"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	uifocus "github.com/YoanWai/agent-manager/internal/ui/focus"
	focusruntime "github.com/YoanWai/agent-manager/internal/ui/focus/runtime"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	uipreview "github.com/YoanWai/agent-manager/internal/ui/preview"
	uicapture "github.com/YoanWai/agent-manager/internal/ui/preview/capture"
	uisettings "github.com/YoanWai/agent-manager/internal/ui/settings"
	uistartup "github.com/YoanWai/agent-manager/internal/ui/startup"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func scrollPreviewFixture(t *testing.T) (*Model, store.Session) {
	t.Helper()
	m := buildModel(t)
	sess := store.Session{ID: newID(), Name: "scroller", Tool: "terminal", Cwd: t.TempDir(), Status: status.Idle}
	command := `i=1; while [ "$i" -le 50 ]; do printf 'preview-line-%03d\n' "$i"; i=$((i+1)); done`
	if runtime.GOOS == "windows" {
		command = `1..50 | ForEach-Object { 'preview-line-{0:D3}' -f $_ }`
	}
	testenv.Must(t, m.services.tmux.Create(sess.ID, sess.Cwd, command, nil, 80, 65))
	t.Cleanup(func() { _ = m.services.tmux.Kill(sess.ID) })
	m.workspace.sessions = append(m.workspace.sessions, sess)
	m.rebuildRows()
	m.selectSessionRow(t, "scroller")
	m.layout.height = 30
	if !testenv.WaitFor(10*time.Second, func() bool {
		pane, err := m.services.tmux.CapturePane(sess.ID)
		if err != nil {
			return false
		}
		m.workspace.preview = pane
		return strings.Contains(pane, "preview-line-050")
	}) {
		t.Fatal("pane did not print numbered rows")
	}
	return m, sess
}

func TestPreviewKeyboardAndWheelUseTheScrollStep(t *testing.T) {
	m, sess := scrollPreviewFixture(t)
	initial, _ := m.rail.Selected()
	_, bottom := m.bodyYRange()
	mouse := func(button tea.MouseButton) tea.MouseMsg {
		return tea.MouseMsg{X: m.dividerX() + 5, Y: bottom - 1, Button: button, Action: tea.MouseActionPress}
	}
	history, err := m.services.tmux.Display(sess.ID, "#{history_size}")
	testenv.Must(t, err)
	if strings.TrimSpace(history) != "0" {
		t.Fatalf("fixture has native history %q, want just cropped rows", history)
	}
	rows := m.previewScrollRows()
	live, start := uipreview.Window(m.workspace.preview, rows, -1)
	full := strings.Split(strings.TrimSuffix(m.workspace.preview, "\n"), "\n")
	for _, tt := range []struct {
		setting string
		lines   int
	}{{"", 3}, {"1", 1}, {"5", 5}} {
		m.mirrorPreference(uisettings.ScrollStepSetting, tt.setting)
		for _, input := range []struct {
			up, down tea.Msg
		}{
			{tea.KeyMsg{Type: tea.KeyCtrlU}, tea.KeyMsg{Type: tea.KeyCtrlD}},
			{mouse(tea.MouseButtonWheelUp), mouse(tea.MouseButtonWheelDown)},
			{uifocus.ExtendedKeyMsg{Name: "C-u"}, uifocus.ExtendedKeyMsg{Name: "C-d"}},
		} {
			_, cmd := m.handleMsg(input.up)
			if cmd == nil {
				t.Fatalf("step %q: %v did not request a capture", tt.setting, input.up)
			}
			m.Update(cmd())
			got := m.workspace.scrollback.View(rows)
			wantEnd := start + len(live) - tt.lines
			if len(got) != rows || got[len(got)-1] != full[wantEnd-1] {
				t.Fatalf("step %q: %v showed %q, want last row %q", tt.setting, input.up, got, full[wantEnd-1])
			}
			m.Update(focusruntime.FrameMsg{SessionID: sess.ID, Preview: "new live frame\n"})
			if current := m.workspace.scrollback.View(rows); len(current) != rows || current[len(current)-1] != full[wantEnd-1] {
				t.Fatalf("live frame replaced scrollback: %q", current)
			}
			_, cmd = m.handleMsg(input.down)
			if cmd != nil || m.workspace.scrollback.Offset(m.previewScrollRows()) != 0 || m.workspace.preview != "new live frame\n" {
				t.Fatalf("%v did not return to the live preview", input.down)
			}
			m.workspace.preview = strings.Join(full, "\n") + "\n"
			if selected, _ := m.rail.Selected(); selected != initial {
				t.Fatalf("preview scroll moved selection to %+v", selected)
			}
		}
	}
}

func TestPreviewScrollDropsResultsFromAnEarlierSelection(t *testing.T) {
	m, _ := scrollPreviewFixture(t)
	m.workspace.sessions = append(m.workspace.sessions, store.Session{ID: "other", Name: "zzz-other"})
	m.rebuildRows()
	_, cmd := m.handleMsg(tea.KeyMsg{Type: tea.KeyCtrlU})
	old := cmd().(previewScrollbackMsg)
	m.moveCursor(1)
	m.Update(old)
	if m.workspace.scrollback.Offset(m.previewScrollRows()) != 0 {
		t.Fatal("old scroll survived selection change")
	}
	m.moveCursor(-1)
	_, cmd = m.handleMsg(tea.KeyMsg{Type: tea.KeyCtrlU})
	current := cmd().(previewScrollbackMsg)
	m.Update(old)
	if m.workspace.scrollback.Offset(m.previewScrollRows()) != 0 {
		t.Fatal("old scroll landed after selecting the same session again")
	}
	if _, cmd := m.handleMsg(tea.KeyMsg{Type: tea.KeyCtrlU}); cmd != nil {
		t.Fatal("old scroll completion released the current capture")
	}
	m.Update(current)
	if got := m.workspace.scrollback.Offset(m.previewScrollRows()); got != 6 {
		t.Fatalf("current capture did not coalesce to the latest scroll offset: %d", got)
	}
}

func TestPreviewScrollCanReturnToLiveAfterThePaneStops(t *testing.T) {
	m, sess := scrollPreviewFixture(t)
	_, cmd := m.handleMsg(tea.KeyMsg{Type: tea.KeyCtrlU})
	if cmd == nil {
		t.Fatal("missing history capture")
	}
	m.Update(cmd())
	testenv.Must(t, m.services.tmux.Kill(sess.ID))
	for i := range m.workspace.sessions {
		if m.workspace.sessions[i].ID == sess.ID {
			m.workspace.sessions[i].Status = status.Dead
		}
	}
	m.rebuildRows()
	m.workspace.preview = "stored final output"
	_, cmd = m.handleMsg(tea.KeyMsg{Type: tea.KeyCtrlD})
	if cmd != nil || m.workspace.scrollback.Offset(m.previewScrollRows()) != 0 ||
		!strings.Contains(ansi.Strip(preparedView(m)), "stored final output") {
		t.Fatal("scrolling down after the pane stopped did not reveal the final output")
	}
}

func TestPreviewScrollCancelsRemoteCapture(t *testing.T) {
	for _, abandon := range []string{"live", "selection"} {
		t.Run(abandon, func(t *testing.T) {
			started := make(chan struct{})
			released := make(chan tea.Msg, 1)
			m := connectedModel(t, &fakeSSH{})
			client := testRemoteClient(t, remote.WithRunner(func(ctx context.Context, _ []string) ([]byte, []byte, error) {
				close(started)
				<-ctx.Done()
				return nil, nil, ctx.Err()
			}))
			client.SetConnections([]remote.Connection{{Name: "box", Destination: "me@box"}})
			m.ssh.Client = client
			if !m.rail.Focus(boxSession("s1")) {
				t.Fatal("could not select remote session")
			}
			_, cmd := m.handleMsg(tea.KeyMsg{Type: tea.KeyCtrlU})
			if cmd == nil {
				t.Fatal("missing remote history capture")
			}
			go func() { released <- cmd() }()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("remote history capture did not start")
			}
			if abandon == "live" {
				m.handleMsg(tea.KeyMsg{Type: tea.KeyCtrlD})
			} else {
				m.moveCursor(-1)
			}
			select {
			case result := <-released:
				m.Update(result)
				if m.errBar.text != "" || m.workspace.scrollback.Offset(m.previewScrollRows()) != 0 {
					t.Fatal("abandoned capture changed the preview")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("abandoned capture did not release the SSH request")
			}
		})
	}
}

func TestPreviewScrollsRemoteSessionsAndTerminals(t *testing.T) {
	var out strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&out, "remote-%03d\n", i)
	}
	fake := &fakeSSH{screen: out.String()}
	m := connectedModel(t, fake)
	for _, id := range []string{"s1", "t1"} {
		target := boxSession(id)
		if !m.rail.Focus(target) {
			t.Fatalf("could not select %s", id)
		}
		m.applyCmd(t, m.syncRemotePreview())
		_, bottom := m.bodyYRange()
		wheel := tea.MouseMsg{X: m.dividerX() + 5, Y: bottom - 1, Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress}
		for _, input := range []tea.Msg{tea.KeyMsg{Type: tea.KeyCtrlU}, wheel} {
			_, cmd := m.handleMsg(input)
			if cmd == nil {
				t.Fatalf("%s: %v did not request remote history", id, input)
			}
			m.Update(cmd())
			frame := ansi.Strip(preparedView(m))
			if !strings.Contains(frame, "remote-057") || strings.Contains(frame, "remote-060") || m.railSelection() != target {
				t.Fatalf("%s: %v did not scroll the selected preview:\n%s", id, input, frame)
			}
			calls := fake.taken()
			if !slices.Contains(calls[len(calls)-1], "--scrollback") {
				t.Fatalf("history request = %v", calls[len(calls)-1])
			}
			m.handleMsg(tea.KeyMsg{Type: tea.KeyCtrlD})
			if live := ansi.Strip(preparedView(m)); !strings.Contains(live, "remote-060") {
				t.Fatalf("%s: Ctrl+D did not return to live output:\n%s", id, live)
			}
		}
	}
}

func TestPreviewSettleDropsStaleGen(t *testing.T) {
	m := &Model{layout: layoutState{width: 120, height: 40}}
	for range 3 {
		m.focus.pane.MovePreview()
	}
	updated, cmd := m.Update(uicapture.SettleMsg{Gen: 2})
	m = updated.(*Model)
	if cmd != nil {
		t.Fatal("stale settle should not schedule previewCmd")
	}
	_, cmd = m.Update(uicapture.SettleMsg{Gen: 3})
	if cmd != nil {
		t.Fatal("settle without a session row should not capture")
	}
}

func TestPreviewCadenceIsIndependentFromStartupAnimation(t *testing.T) {
	tests := []struct {
		name string
		rows []treeRow
		want time.Duration
	}{
		{"selected starting", []treeRow{{sess: store.Session{ID: "a", Status: status.Starting}}}, uicapture.IntervalLive},
		{"selected working", []treeRow{{sess: store.Session{ID: "a", Status: status.Working}}, {sess: store.Session{ID: "b", Status: status.Starting}}}, uicapture.IntervalLive},
		{"selected idle", []treeRow{{sess: store.Session{ID: "a", Status: status.Idle}}, {sess: store.Session{ID: "b", Status: status.Starting}}}, uicapture.IntervalCalm},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Model{rail: railModelFromRows(tt.rows, 0)}
			for _, row := range tt.rows {
				if !row.isGroup {
					m.workspace.sessions = append(m.workspace.sessions, row.sess)
				}
			}
			if got := m.previewInterval(); got != tt.want {
				t.Fatalf("preview interval = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMoveCursorDebouncesPreview(t *testing.T) {
	m := &Model{
		layout: layoutState{
			width:  120,
			height: 40,
		},
		rail: railModelFromRows([]treeRow{
			{sess: store.Session{ID: "a", Name: "a"}},
			{sess: store.Session{ID: "b", Name: "b"}},
		}, 0),
		workspace: workspace{sessions: []store.Session{{ID: "a", Name: "a"}, {ID: "b", Name: "b"}}},
	}
	cmd := m.moveCursor(1)
	if selected, ok := m.rail.SelectedSession(); !ok || selected != "b" {
		t.Fatalf("selected = %q, %v want b", selected, ok)
	}
	if got := m.focus.pane.PreviewGeneration(); got != 1 {
		t.Fatalf("previewGen = %d want 1", got)
	}
	if cmd == nil {
		t.Fatal("move should schedule a settle tick")
	}
	// tea.Tick cmds sleep; invoke the settle path directly for the gen check.
	msg := uicapture.SettleMsg{Gen: 1}
	// A second move bumps gen; the first settle is now stale.
	m.moveCursor(-1)
	if got := m.focus.pane.PreviewGeneration(); got != 2 {
		t.Fatalf("previewGen = %d want 2", got)
	}
	updated, next := m.Update(msg)
	m = updated.(*Model)
	if next != nil {
		t.Fatal("stale settle after second move must not capture")
	}
	// Fresh settle for the current gen with a session should schedule previewCmd.
	_, next = m.Update(uicapture.SettleMsg{Gen: m.focus.pane.PreviewGeneration()})
	if next == nil {
		t.Fatal("current settle should schedule a capture")
	}
}

// The preview has to follow the pane on its own, without the cursor being
// touched: a manager whose preview only refreshes on selection is a
// screenshot, not a monitor.
func TestPreviewFollowsPaneWithoutCursorMoves(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	createSession(t, m, "watcher", t.TempDir(), "")
	m.selectSessionRow(t, "watcher")
	sess := m.sessionRows()[0]

	waitForPane := func(marker string) {
		t.Helper()
		if !testenv.WaitFor(5*time.Second, func() bool {
			// Only the poll cycle runs here; nothing selects or moves.
			m.applyCmd(t, m.refreshCmd())
			return strings.Contains(ansi.Strip(m.workspace.preview), marker)
		}) {
			t.Fatalf("preview never picked up %q, has:\n%s", marker, ansi.Strip(m.workspace.preview))
		}
	}

	if err := m.services.tmux.SendText(sess.ID, "first-line"); err != nil {
		t.Fatalf("send text: %v", err)
	}
	waitForPane("first-line")

	if err := m.services.tmux.SendText(sess.ID, "second-line"); err != nil {
		t.Fatalf("send text: %v", err)
	}
	waitForPane("second-line")

	// The frame has to carry it too, not just the model field.
	if view := ansi.Strip(preparedView(m)); !strings.Contains(view, "second-line") {
		t.Fatalf("frame missing the newest pane content:\n%s", view)
	}
}

func TestTypedPromptsAreHeldPerSession(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	createSession(t, m, "typed-a", t.TempDir(), "")
	createSession(t, m, "typed-b", t.TempDir(), "")
	index := func(name string) int {
		for i, s := range m.workspace.sessions {
			if s.Name == name {
				return i
			}
		}
		t.Fatalf("no session named %q", name)
		return -1
	}
	a, b := index("typed-a"), index("typed-b")
	aID, bID := m.workspace.sessions[a].ID, m.workspace.sessions[b].ID
	hold := func(i int, text string, at time.Time) {
		sess := m.workspace.sessions[i]
		m.holdTypedPrompt(uicapture.TypedPrompt{Session: sess, ID: sess.ID, Text: text, At: at})
	}
	commit := func() {
		m.commitTypedPrompt()
		m.drainEffects(t)
	}
	lastPrompt := func(id string) string {
		got, err := m.services.store.Get(id)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		return got.LastPrompt
	}

	// A's capture lands after B's: both drafts are still waiting on their
	// sessions to turn working.
	hold(a, "prompt for a", time.Now())
	hold(b, "prompt for b", time.Now())
	m.workspace.sessions[a].Status = status.Working
	m.workspace.sessions[b].Status = status.Working
	commit()
	if got := lastPrompt(aID); got != "prompt for a" {
		t.Fatalf("a's last prompt = %q, want %q", got, "prompt for a")
	}
	if got := lastPrompt(bID); got != "prompt for b" {
		t.Fatalf("b's last prompt = %q, want %q", got, "prompt for b")
	}

	hold(a, "stale for a", time.Now().Add(-2*uicapture.TypedPromptGrace))
	hold(b, "fresh for b", time.Now())
	m.workspace.sessions[b].Status = status.Idle
	commit()
	if got := lastPrompt(aID); got != "prompt for a" {
		t.Fatalf("an expired draft overwrote a's last prompt with %q", got)
	}
	if got := lastPrompt(bID); got != "prompt for b" {
		t.Fatalf("b's draft committed before b turned working: %q", got)
	}
	m.workspace.sessions[b].Status = status.Working
	commit()
	if got := lastPrompt(bID); got != "fresh for b" {
		t.Fatalf("b's last prompt = %q, want the draft that waited for working", got)
	}
}

// Every line of a detail head has to stay inside the content column: a fact
// that overflows tears the panel beside it.
func TestDetailHeadsFitTheirColumn(t *testing.T) {
	for _, width := range []int{28, 40, 60, 76, 120} {
		session := shotModel()
		session.workspace.sessions[3].WorktreeBranch = "am/add-rate-limiting"
		session.rebuildRows()
		session.workspace.queuedMessages = map[string]int{"add-rate-limiting": 2}

		group := shotModel()
		for i, row := range railRows(group) {
			if row.isGroup && row.group == "backend" {
				setRailCursor(group, i)
			}
		}
		heads := map[string]string{
			"session": session.viewDetail(width),
			"group":   group.viewDetail(width),
			"roster":  group.viewGroupAgents("backend", width, 12),
		}
		for name, head := range heads {
			for i, line := range strings.Split(head, "\n") {
				if got := ansi.StringWidth(line); got > width {
					t.Errorf("%s head at %d: line %d is %d wide: %q", name, width, i, got, ansi.Strip(line))
				}
			}
		}

		// The head's height feeds previewPaneHeight, so a fourth line would
		// tmux-resize every live pane the moment a message arrived.
		lines := strings.Split(heads["session"], "\n")
		if len(lines) != 3 {
			t.Errorf("badged head at %d is %d lines: %q", width, len(lines), ansi.Strip(heads["session"]))
		}
		if !strings.Contains(ansi.Strip(lines[0]), "✉2") {
			t.Errorf("head at %d dropped the badge: %q", width, ansi.Strip(lines[0]))
		}
	}
}

// The branch chip is the first thing the head gives up, then the tool chip,
// so the name and the state survive the narrowest columns.
func TestDetailHeadShedsChipsBeforeFacts(t *testing.T) {
	m := shotModel()
	m.workspace.sessions[3].WorktreeBranch = "am/add-rate-limiting"
	m.rebuildRows()

	wide := ansi.Strip(strings.Split(m.viewDetail(120), "\n")[0])
	for _, want := range []string{"add-rate-limiting", "claude", "am/add-rate-limiting", "working"} {
		if !strings.Contains(wide, want) {
			t.Fatalf("wide head is missing %q: %q", want, wide)
		}
	}
	if strings.Contains(wide, "✉") {
		t.Errorf("head badged a session holding no queued message: %q", wide)
	}
	mid := ansi.Strip(strings.Split(m.viewDetail(60), "\n")[0])
	if strings.Contains(mid, "am/add-rate-limiting") {
		t.Errorf("60 columns kept the branch chip: %q", mid)
	}
	narrow := ansi.Strip(strings.Split(m.viewDetail(30), "\n")[0])
	if !strings.Contains(narrow, "add-rate") || !strings.Contains(narrow, "working") {
		t.Errorf("30 columns dropped a fact instead of trimming the name: %q", narrow)
	}
}

// A group head names the key that spawns into it, since the same key answers
// a session and is read as belonging to sessions alone. The state breakdown
// is the reading on that row, so a column too tight for both keeps it.
func TestGroupHeadNamesTheSpawnKey(t *testing.T) {
	m := shotModel()
	for i, row := range railRows(m) {
		if row.isGroup && row.group == "backend" {
			setRailCursor(m, i)
		}
	}
	wide := ansi.Strip(m.viewDetail(76))
	if !strings.Contains(wide, "space") || !strings.Contains(wide, "new agent") {
		t.Errorf("wide group head does not name the spawn key: %q", wide)
	}
	narrow := ansi.Strip(m.viewDetail(40))
	if strings.Contains(narrow, "new agent") {
		t.Errorf("narrow group head kept the hint over the state: %q", narrow)
	}
	if !strings.Contains(narrow, "working") {
		t.Errorf("narrow group head lost the state breakdown: %q", narrow)
	}
}

// blankCapture is what tmux hands back for a session whose agent has not
// painted yet: one empty row per pane line, not an empty capture.
const blankCapture = "\n\n\n\n\n\n\n\n\n\n"

func previewModel(sessionStatus, preview string) *Model {
	session := store.Session{ID: "boot", Name: "boot", Status: sessionStatus}
	return &Model{layout: layoutState{width: 120, height: 40}, workspace: workspace{preview: preview, sessions: []store.Session{session}}, rail: railModelFromRows([]treeRow{{sess: session}}, 0)}
}

func previewText(m *Model) string {
	var out []string
	for _, line := range m.previewLines(80, 12, "  ") {
		out = append(out, ansi.Strip(line.Text))
	}
	return strings.Join(out, "\n")
}

func TestPreviewBottomAlignsCompactPane(t *testing.T) {
	m := previewModel(status.Finished, "todo\ncomposer"+strings.Repeat("\n", 10))
	m.push(newFocusSurface(m))
	m.focus.pane.Enter(uifocus.EnterContext{SessionID: "boot"})
	lines := strings.Split(previewText(m), "\n")
	if strings.TrimSpace(lines[10]) != "todo" || strings.TrimSpace(lines[11]) != "composer" {
		t.Fatalf("compact pane was not bottom aligned: %q", lines)
	}
	wantY := m.listChromeRows() + 10
	box := m.focus.pane.FrameBox()
	if !box.Valid || box.Y != wantY || box.Height != 2 {
		t.Fatalf("pane box = %+v, want two rows starting at %d", box, wantY)
	}
}

// A launching agent paints nothing for a while, and the blank block that
// leaves reads as a broken session; the preview says it is coming up. The
// blank rows are still the session's pane, so they stay hit-testable.
func TestPreviewShowsLoaderWhileSessionStarts(t *testing.T) {
	m := previewModel(status.Starting, blankCapture)
	if got := previewText(m); !strings.Contains(got, "starting up") {
		t.Fatalf("preview should carry the launch loader, got %q", got)
	}
}

// With no capture at all there are no pane rows to ride, so the loader
// stands in for the empty-preview line.
func TestPreviewShowsLoaderBeforeTheFirstCapture(t *testing.T) {
	m := previewModel(status.Starting, "")
	got := previewText(m)
	if !strings.Contains(got, "starting up") {
		t.Fatalf("preview should carry the launch loader, got %q", got)
	}
	if strings.Contains(got, "(no output yet)") {
		t.Fatalf("a starting session should not read as empty, got %q", got)
	}
}

func TestPreviewLoaderClearsOnFirstFrame(t *testing.T) {
	m := previewModel(status.Starting, "❯ hello\n")
	got := previewText(m)
	if strings.Contains(got, "starting up") {
		t.Fatalf("a captured frame should replace the loader, got %q", got)
	}
	if !strings.Contains(got, "hello") {
		t.Fatalf("preview should paint the captured frame, got %q", got)
	}
}

// Only the launch state spins: a session that is up with a cleared pane, and
// one that never came up at all, both keep the plain preview.
func TestPreviewSkipsLoaderForSettledSessions(t *testing.T) {
	live := previewModel(status.Idle, blankCapture)
	if got := previewText(live); strings.Contains(got, "starting up") {
		t.Fatalf("an idle session must not spin, got %q", got)
	}
	gone := previewModel(status.Dead, "")
	if got := previewText(gone); !strings.Contains(got, "(no output yet)") {
		t.Fatalf("a session that failed to start should read as empty, got %q", got)
	}
}

func TestPreviewLoaderIsCenteredAndMovesOnThePreviewTick(t *testing.T) {
	m := previewModel(status.Starting, blankCapture)
	first := previewText(m)
	lines := strings.Split(first, "\n")
	painted := make([]int, 0, 6)
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			painted = append(painted, i)
		}
	}
	if len(painted) != 6 || painted[0] != 3 || painted[5] != 8 {
		t.Fatalf("loader rows = %v, want the middle of a 12-row preview", painted)
	}
	if strings.Count(first, "●") != 1 || strings.Count(first, "•") != 1 {
		t.Fatalf("loader should show one head and one trailing dot, got %q", first)
	}
	for _, row := range painted {
		left := len(lines[row]) - len(strings.TrimLeft(lines[row], " "))
		content := strings.TrimSpace(lines[row])
		right := 80 - left - ansi.StringWidth(content)
		if diff := left - right; diff < -1 || diff > 1 {
			t.Fatalf("loader row %q is not centered: left=%d right=%d", lines[row], left, right)
		}
	}
	m.Update(uistartup.TickMsg{})
	if next := previewText(m); next == first {
		t.Fatal("preview loader did not move on the startup tick")
	}
}

// The loader borrows no mark that already names a state: a frame caught
// mid-turn would otherwise read as that state, and the detail head above
// the preview is painting the real one.
func TestPreviewLoaderFramesAreNotStatusMarks(t *testing.T) {
	states := []string{status.Working, status.Starting, status.Waiting, status.Finished, status.Errored, status.Dead, status.Idle}
	for _, frame := range presentation.GlyphsFor("").StartupFrames {
		for _, state := range states {
			if frame == presentation.GlyphsFor("").StatusGlyph(state) {
				t.Fatalf("loader frame %q is the %s mark", frame, state)
			}
		}
	}
}

// A focused pane is the screen the user types on, so its first captured row
// keeps the caret drawn there rather than the loader.
func TestPreviewLeavesTheFocusedPaneAlone(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	m := previewModel(status.Starting, blankCapture)
	m.push(newFocusSurface(m))
	m.focus.pane.Enter(uifocus.EnterContext{SessionID: "boot"})
	setFocusCursor(m, paneCursor{ok: true})
	lines := m.previewLines(80, 12, "  ")
	first := lines[m.focus.pane.FrameBox().Y-m.listChromeRows()].Text
	if strings.Contains(ansi.Strip(first), "starting up") {
		t.Fatalf("the loader took the focused pane's first row: %q", first)
	}
	if !strings.Contains(first, "\x1b[") {
		t.Fatalf("focused row 0 lost its caret: %q", first)
	}
}
