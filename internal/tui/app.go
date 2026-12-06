package tui

import (
	"context"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/api"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// screen is what the body shows: the frame of the place on show, or a full screen over it.
// Overlays (the environment picker, help) are screens too: esc or any key returns to the screen
// they came from.
type screen int

const (
	screenMain screen = iota // the frame: the sidebar and the place on show (frame.go)
	screenEnvs
	screenHelp
	screenActivity    // the connections and decisions log
	screenEntry       // one entry of the log, and its rule
	screenNew         // the form of a new computer
	screenProgress    // a new computer's create or a fork, until it is ready
	screenCheckpoints // a computer's checkpoints
	screenSettings    // the sections of Settings
	screenComputers   // every computer of the environment
)

// notice is the one line under the key bar: what the last action did, or what went wrong.
type notice struct {
	text   string
	failed bool
}

// Timing of the background work. Requests give up after requestTimeout; a burst of change
// events refetches once, debounced; a lost event stream is retried every reconnectDelay.
const (
	requestTimeout = 15 * time.Second
	refreshDelay   = 300 * time.Millisecond
	reconnectDelay = 3 * time.Second
)

// app is the terminal UI's model: the data behind the screens, the screen on show, and what the
// user is doing with it. Commands return the messages that Update applies.
type app struct {
	ctx    context.Context
	client *Client
	addr   string // the Studio's loopback address, for the browser hints

	width, height int
	now           time.Time

	envs      []store.Environment
	env       store.Environment // the environment on show; zero until the list arrives
	sandboxes []sandboxes.View
	teammates map[string]string // names by ID
	team      []store.Teammate  // the teammates of the environment, in the API's order
	approvals []api.ApprovalView
	known     map[string]bool // the pending approvals of the last load, to spot new ones
	primed    bool            // whether the first approvals load happened

	loaded     bool // the first sandbox list of the environment arrived
	offline    bool // the event stream is down
	stream     <-chan events.Event
	refreshing bool // a debounced refresh is scheduled

	screen      screen
	helpBack    screen             // where help returns to, and whose keys it lists
	helpPart    string             // the part of the frame help was opened from, whose keys it lists: home, thread, mate, computer
	here        place              // the place on show
	history     []place            // the places esc goes back through, the last one shown last
	focus       focusArea          // the part of the frame that has Studio's keys
	flip        bool               // below splitWidth, the main column shows the computer instead of the thread
	drawer      bool               // below paneWidth, the sidebar is drawn over the body and has the keys
	zoom        bool               // the column with the keys takes the whole frame
	comp        computerState      // the computer pane's computer and tab
	chats       chatState          // the thread on show, or the one in Home's reading pane
	activity    activityState      // the Activity screens
	pager       pagerState         // the review of a git approval on show
	changes     changesState       // the Changes tab of the computer on show
	files       filesState         // the Files tab of the computer on show
	newSb       newState           // a new computer, from its form to its create's end
	checkpoints checkpointState    // the checkpoints screen
	ports       portsState         // the open ports of the sandbox on the detail screen
	at          rowKind            // what the sidebar's cursor is on: Home, a teammate, a thread, a computer, a place
	mate        string             // the teammate whose row or thread the cursor is on
	cursor      int                // the selected computer, among the visible ones
	sub         int                // the thread or terminal the cursor is on, under its teammate or computer; -1 for the computer
	rowPlace    envPlace           // the ENVIRONMENT row the cursor is on
	rowAction   rowAction          // the + row the cursor is on
	sess        sessionsState      // the threads and terminals, which Home lists under teammates and computers
	computers   computersState     // the Computers screen
	choices     map[string]*choice // the approvals' choices, by the ID of a card's first approval
	split       map[string]bool    // the approvals reviewed one by one, out of their group
	picker      int                // the environment picker's cursor
	filtering   bool               // Activity's filter takes the keys
	search      searchState        // Search Studio, ctrl+k
	confirm     *sandboxes.View    // the sandbox a delete waits for y or n about
	typing      *linePrompt        // the line of text the notice line asks for, if any
	notice      notice
	keys        help.Model

	look     look         // plain, or visual with the palette
	pal      palette      // the visual look's colors
	spin     int          // the spinner's frame
	spinning bool         // a tick of the spinner is on its way
	usage    usageState   // the CPU and memory of the running sandboxes, for the sparklines
	lineage  lineageState // the history of the sandbox in the detail pane
	mouse    mouseState   // the last click, and where the screen's rows lead
	toast    toastState   // the result or error the visual look shows at the top right
	slide    slideState   // the new cards sliding in
	net      netState     // the connections of the sandbox in Home's network column
	picture  pictureState // the browser of the teammate in Home's dashboard
	pane     paneState    // what Home's pane shows, and whether it has the keys
	buttons  buttonFocus  // the control the arrows are on
	resuming *resumeState // what a decision away from a session returns to
	home     homeState    // Home's row: the decisions it lists, and the last one u undoes
	inbox    inboxState   // Home's list: its cursor, the reading pane's scroll and the teammates' next runs
	mates    mateState    // the tasks and facts of the teammate on show
	settings settingsState
}

// newApp returns the model for a session with the Studio at addr. Its first screen loads on Init.
func newApp(ctx context.Context, client *Client, addr string) *app {
	h := help.New()
	h.Styles = helpStyles()
	h.ShortSeparator = "  "
	return &app{
		ctx: ctx, client: client, addr: addr,
		now:       time.Now(),
		teammates: map[string]string{},
		known:     map[string]bool{},
		choices:   map[string]*choice{},
		split:     map[string]bool{},
		keys:      h,
		width:     defaultWidth,
		height:    defaultHeight,
		look:      look{plain: true},
		at:        atHome,
		sub:       -1,
	}
}

// setLook switches between the plain and the visual look, and resolves the palette for it.
func (m *app) setLook(l look) {
	m.look = l
	m.pal = newPalette(l)
}

// Init starts the first loads, the event stream and the clock that refreshes uptimes. The
// visual look asks the terminal for its background, to pick the web's light or dark hues.
func (m *app) Init() tea.Cmd {
	cmds := []tea.Cmd{m.loadEnvs(), m.loadApprovals(), m.subscribe(), clock()}
	if !m.look.forced {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

// Update applies one message to the model and returns the commands it starts. The detail
// screen's ports are read while it is on show, whichever way the user got there, as are the
// usage and history the visual look draws, and the spinner turns while something on show runs.
func (m *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	return next, tea.Batch(cmd, m.watchInbox(), m.watchPorts(), m.watchUsage(), m.watchLineage(), m.watchSpin(),
		m.watchToast(), m.watchSlide(), m.watchNet(), m.watchPicture(), m.watchSessions(), m.watchPane(),
		m.watchHome(), m.watchMate(), m.watchChanges(), m.watchFiles())
}

// update applies one message to the model.
func (m *app) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if cmd, ok := m.chatUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.activityUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.newUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.checkpointsUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.portsUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.liveUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.netUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.pictureUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.sessionsUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.paneUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.changesUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.filesUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.searchUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.homeUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.inboxUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.mateUpdate(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.settingsUpdate(msg); ok {
		return m, cmd
	}
	if m.motionUpdate(msg) {
		return m, nil
	}
	switch msg := msg.(type) {
	case tea.ColorProfileMsg:
		m.setLook(lookFor(msg.Profile, m.look.forced, m.look.light))
	case tea.BackgroundColorMsg:
		l := m.look
		l.light = !msg.IsDark()
		m.setLook(l)
	case tea.MouseClickMsg:
		return m.click(msg)
	case tea.MouseWheelMsg:
		m.wheel(msg)
		return m, m.earlierTurns()
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.keys.SetWidth(msg.Width)
	case tea.KeyPressMsg:
		return m.key(msg)
	case tea.PasteMsg:
		return m, m.paste(msg.Content)
	case clockMsg:
		m.now = time.Time(msg)
		return m, clock()
	case envsLoaded:
		if msg.err != nil {
			m.fail(msg.err)
			return m, nil
		}
		m.envs = msg.envs
		if m.env.ID == "" && len(m.envs) > 0 {
			m.env = m.envs[0]
			return m, m.loadSandboxes()
		}
	case sandboxesLoaded:
		if msg.env != m.env.ID {
			return m, nil // the environment changed while this was on its way
		}
		if msg.err != nil {
			m.fail(msg.err)
			return m, nil
		}
		prev := ""
		if sb := m.selected(); sb != nil {
			prev = sb.ID
		}
		first := !m.loaded
		m.loaded = true
		m.sandboxes = msg.list
		m.team = msg.teammates
		m.teammates = map[string]string{}
		for _, t := range msg.teammates {
			m.teammates[t.ID] = t.Name
		}
		if _, ok := m.mateOf(m.mate); m.at == atMate && !ok {
			m.at = atHome // the teammate under the cursor is gone
		}
		m.reselect(prev)
		var cmd tea.Cmd
		if !m.placeLives(m.here) {
			if m.here.kind == placeComputer || m.here.kind == placeThread {
				m.report("That computer was deleted.", true)
			}
			cmd = m.back()
		} else if first {
			m.cursorToHere()
		}
		if m.screen == screenComputers {
			m.computersFollow()
		}
		m.followProgress()
		m.lineage.stale = true // a checkpoint, a fork or a restore adds to the history
		return m, cmd
	case approvalsLoaded:
		if msg.err != nil {
			m.fail(msg.err)
			return m, nil
		}
		return m, tea.Batch(m.setApprovals(msg.list), m.resume())
	case subscribed:
		if msg.err != nil {
			m.offline = true
			return m, reconnect()
		}
		m.offline, m.stream = false, msg.ch
		return m, listen(msg.ch)
	case eventReceived:
		cmds := []tea.Cmd{listen(m.stream)}
		if !m.refreshing {
			m.refreshing = true
			cmds = append(cmds, refreshAfter())
		}
		return m, tea.Batch(cmds...)
	case streamEnded:
		m.offline, m.stream = true, nil
		return m, reconnect()
	case reconnectDue:
		return m, tea.Batch(m.subscribe(), m.refresh())
	case refreshDue:
		m.refreshing = false
		return m, m.refresh()
	case actionDone:
		if msg.err != nil {
			m.report(msg.err.Error(), true)
		} else {
			m.report(msg.done, false)
		}
		if msg.undo != nil {
			msg.undo.until = time.Now().Add(undoFor)
			m.home.undo = msg.undo
		}
		if msg.sent != "" {
			delete(m.changes.comments, msg.sent)
		}
		return m, m.refresh()
	}
	return m, nil
}

// refresh refetches what the screens show: the sandboxes of the environment, the pending
// approvals of every environment, and the list of the screen on show.
func (m *app) refresh() tea.Cmd {
	cmds := []tea.Cmd{m.loadSandboxes(), m.loadApprovals()}
	if m.screen == screenMain {
		cmds = append(cmds, m.readSessions(false))
	}
	if m.screen == screenCheckpoints {
		cmds = append(cmds, m.loadCheckpoints())
	}
	if m.inboxShows() {
		cmds = append(cmds, m.loadLead())
	}
	if m.changes.tick != 0 && !m.changes.busy {
		m.changes.tick = 0 // the Changes tab reads git again
	}
	return tea.Batch(cmds...)
}

// paste takes pasted text into the field that takes the keys: search, the notice line's prompt,
// Activity's filter or the composer: a paste into the composer can open its menu, which reads
// the files.
func (m *app) paste(text string) tea.Cmd {
	switch {
	case m.search.open:
		m.search.query.paste(strings.Join(strings.Fields(text), " "))
		m.search.sel = 0
	case m.typing != nil && m.typing.name:
		m.typing.text.paste(strings.ToLower(strings.Join(strings.Fields(text), "")))
	case m.typing != nil:
		m.typing.text.paste(strings.Join(strings.Fields(text), " "))
	case m.filtering:
		m.activity.filter += strings.Join(strings.Fields(text), " ")
		m.activity.cursor = 0
	case m.chats.on && m.chats.composing:
		m.chats.draft.paste(text)
		return m.menuEdited()
	case m.paneFocused() && m.pane.term != nil:
		m.pane.term.paste(text)
	case m.screen == screenNew && m.newSb.step == stepName:
		m.newSb.name.paste(strings.ToLower(strings.Join(strings.Fields(text), "")))
	}
	return nil
}

// setApprovals stores the pending approvals. The first load announces nothing; a later load
// that brings an approval the last one did not have rings the terminal bell once.
func (m *app) setApprovals(list []api.ApprovalView) tea.Cmd {
	var fresh []string
	known := make(map[string]bool, len(list))
	for _, a := range list {
		known[a.ID] = true
		if m.primed && !m.known[a.ID] {
			fresh = append(fresh, a.ID)
		}
	}
	m.approvals, m.known, m.primed = list, known, true
	if len(fresh) > 0 {
		if m.inboxShows() {
			m.slideIn(fresh)
		}
		return bell()
	}
	return nil
}

// fail shows an error from a background load. The screens keep the data they had.
func (m *app) fail(err error) {
	m.report(err.Error(), true)
}

func (m *app) setNotice(text string, failed bool) {
	m.notice = notice{text: text, failed: failed}
}

// reselect puts the cursor back on the sandbox prev when it is still visible, reporting whether
// it is, and keeps the cursor in range otherwise, on a sandbox's own row.
func (m *app) reselect(prev string) bool {
	visible := m.visible()
	found := false
	for i, sb := range visible {
		if sb.ID == prev {
			m.cursor, found = i, true
		}
	}
	if !found {
		m.sub = -1
	}
	m.cursor = min(max(m.cursor, 0), max(len(visible)-1, 0))
	return found
}

// selected is the computer under the cursor, or nil when none is visible: on a teammate's row,
// its first computer, on a thread its computer, and none on Home's row or a place's.
func (m *app) selected() *sandboxes.View {
	switch m.at {
	case atHome, atPlace, atAction:
		return nil
	case atMate:
		if list := m.sandboxesOf(m.mate); len(list) > 0 {
			return &list[0]
		}
		return nil
	}
	visible := m.visible()
	if m.cursor < 0 || m.cursor >= len(visible) {
		return nil
	}
	sb := visible[m.cursor]
	return &sb
}

// visible is the sandboxes, in the order the API lists them.
func (m *app) visible() []sandboxes.View {
	return m.sandboxes
}

// pendingFor counts the pending approvals of one sandbox.
func (m *app) pendingFor(sandboxID string) int {
	n := 0
	for _, a := range m.approvals {
		if a.SandboxID == sandboxID {
			n++
		}
	}
	return n
}

// size is the terminal size the frame is laid out for.
func (m *app) size() (int, int) {
	return m.width, m.height
}

// browserURL is the address of a page of the web UI, for hints that send the user there.
func (m *app) browserURL(path string) string {
	if m.client != nil && m.client.URL() != "" {
		return m.client.URL() + path // Studio's origin: a remote Studio's listener, for a paired terminal
	}
	return "http://" + m.addr + path
}

// sandboxByID is the sandbox with the ID in the list of the environment on show.
func (m *app) sandboxByID(id string) (sandboxes.View, bool) {
	for _, sb := range m.sandboxes {
		if sb.ID == id {
			return sb, true
		}
	}
	return sandboxes.View{}, false
}
