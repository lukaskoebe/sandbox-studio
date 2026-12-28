package tui

import (
	"fmt"
	"net/http"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lukaskoebe/sandbox-studio/internal/api"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
)

// pagerState is the review of one git approval: the push's facts, its commits and its diff, or
// the pull request it would open, which the user scrolls before deciding. The Changes tab shows
// it beside its rail, and a review place alone when its computer isn't in the environment.
type pagerState struct {
	approval api.ApprovalView
	scroll   int  // the first line on show
	unified  bool // v turned side by side off, on a terminal wide enough for it
	openPR   bool // approving the push also opens the pull request its review offers

	// lines caches the review laid out for width, which a long diff makes worth keeping, and
	// files where each file's diff starts in it.
	width int
	side  bool
	lines []string
	files []diffFile
	refs  []diffRef
}

// diffFile is one file of a push's diff: its path, its lines added and removed, and the line of
// the review its diff starts on.
type diffFile struct {
	path       string
	adds, dels int
	line       int
}

// The keys of the pager. y, n and i decide as the web's review does: approve and push (or open
// the pull request), reject, ignore.
var (
	keyPush      = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "approve and push"))
	keyForcePush = key.NewBinding(key.WithKeys("F"), key.WithHelp("F", "force-push"))
	keyOpenPR    = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "open pull request"))
	keyReject    = key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "reject"))
	keyChanges   = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "request changes"))
	keySendNote  = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "send"))
	keyReview    = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "review"))
	keyScrollBar = key.NewBinding(key.WithKeys("pgdown"), key.WithHelp("↑↓/pgdn", "scroll"))
	keyPrevFile  = key.NewBinding(key.WithKeys("["))
	keyNextFile  = key.NewBinding(key.WithKeys("]"))
	keyFilesBar  = key.NewBinding(key.WithKeys("]"), key.WithHelp("[/]", "file"))
	keySide      = key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "side by side"))
	keyTogglePR  = key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "pull request"))
	keyOpenLater = key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "open pull request"))
)

// sideWidth is the width from which the visual look shows a diff's hunks side by side.
const sideWidth = 160

// openReview shows the review of a push or pull request in its computer's Changes tab: beside
// the place on show when it shows that computer, else on the computer's own. A push of a computer
// the environment on show hasn't gets a review place, the review alone.
func (m *app) openReview(a api.ApprovalView) tea.Cmd {
	m.reviewOn(a)
	m.pager.scroll = 0
	sb, ok := m.sandboxByID(a.SandboxID)
	if !ok || a.EnvironmentID != m.env.ID {
		return m.open(place{kind: placeReview, review: a.ID})
	}
	var cmd tea.Cmd
	if on := m.computerOn(); on == nil || on.ID != sb.ID || m.here.kind == placeHome || m.screen != screenMain {
		cmd = m.open(place{kind: placeComputer, sandbox: sb.ID})
	}
	if m.changes.sandbox != sb.ID {
		m.changes = changesState{sandbox: sb.ID, gen: m.changes.gen + 1}
	}
	m.changes.cursor, m.changes.scroll = "review/"+a.ID, 0
	m.changesView()
	return cmd
}

// reviewByID is a review the environment's requests or the review on show have.
func (m *app) reviewByID(id string) (api.ApprovalView, bool) {
	for _, a := range m.approvals {
		if a.ID == id {
			return a, true
		}
	}
	if m.pager.approval.ID == id && id != "" {
		return m.pager.approval, true
	}
	return api.ApprovalView{}, false
}

// decided is where a decision made on a review leaves you: a review place goes back, and the
// Changes tab stays, its rail showing what came of it.
func (m *app) decided() tea.Cmd {
	if m.here.kind == placeReview && m.screen == screenMain {
		return m.back()
	}
	return nil
}

// pagerLines is the review laid out for width w, its hunks side by side when side is set.
func (m *app) pagerLines(w int, side bool) []string {
	p := &m.pager
	if p.lines == nil || p.width != w || p.side != side {
		p.lines, p.files, p.refs = m.reviewLines(p.approval, w, side)
		p.width, p.side = w, side
	}
	return p.lines
}

// sideBySide reports whether a review place of w cells shows its hunks side by side: in the
// visual look, from sideWidth cells, unless v turned it off.
func (m *app) sideBySide(w int) bool {
	return !m.look.plain && w >= sideWidth && !m.pager.unified
}

// splitWidth is the width from which the git review shows its file list beside the diff.
const splitWidth = 120

// pagerSplit reports whether the review shows its file list beside the diff.
func (m *app) pagerSplit(w int) bool {
	a := m.pager.approval
	return !m.look.plain && w >= splitWidth && a.Git != nil && a.Git.Review != nil &&
		strings.Contains(a.Git.Review.Diff, "diff --git")
}

// pagerListWidth is the width of the review's file list.
func pagerListWidth(w int) int {
	return min(max(w/5, 24), 36)
}

// reviewWidth is the width the review is laid out in: what the file list leaves.
func (m *app) reviewWidth(w int) int {
	if m.pagerSplit(w) {
		return w - pagerListWidth(w) - 2
	}
	return w
}

// reviewLayout is the width the review on show is laid out in, and whether side by side: a
// review place's main column less its file list, or the Changes tab's main.
func (m *app) reviewLayout() (int, bool) {
	if m.here.kind == placeReview {
		w := m.mainW()
		return m.reviewWidth(w), m.sideBySide(w)
	}
	w, _, pw := m.changesMainRect()
	return max(w, 1), m.changesSide(pw)
}

// pagerFiles are the files of the review on show, with where each one starts.
func (m *app) pagerFiles() []diffFile {
	m.pagerLines(m.reviewLayout())
	return m.pager.files
}

// currentFile is the file whose diff the top of the view is in, or -1 above the first.
func (m *app) currentFile() int {
	cur := -1
	for i, f := range m.pagerFiles() {
		if f.line <= m.pager.scroll {
			cur = i
		}
	}
	return cur
}

// reviewLines lays out a git approval as the web's review does: the facts, the pull request,
// the commits and the diff, its hunks side by side when side is set. It returns where each
// file's diff starts.
func (m *app) reviewLines(a api.ApprovalView, w int, side bool) ([]string, []diffFile, []diffRef) {
	git := a.Git
	title := styleAccent.Render(kindTitle(a.Kind))
	if !m.look.plain {
		title = m.pal.hue(areaGit).Bold(true).Render(kindChip(a))
	}
	lines := []string{title + "  " + styleBold.Render(clip(gitSummary(a), max(w-lipgloss.Width(title)-2, 8))), ""}
	prose := func(text string) { // a sentence, wrapped to the review's measure
		for _, l := range wrapText(text, min(w, 76)) {
			lines = append(lines, styleDim.Render(l))
		}
	}
	rv, pr := git.Review, git.PullRequest
	if rv != nil && !m.look.plain {
		lines[1] = m.changeStrip(rv.Files, rv.Additions, rv.Deletions)
		lines = append(lines, "")
	}
	lines = append(lines, fact("Repository", strings.Join(nonEmpty(git.Push.ForgeName, git.Push.Owner, git.Push.Repo), "/")))
	sandbox := firstNonEmpty(approvalSource(a), git.Push.SandboxID)
	if git.Push.TeammateName != "" {
		sandbox += styleDim.Render(" · teammate ") + git.Push.TeammateName
	}
	lines = append(lines, fact("Computer", sandbox))
	branch := ""
	switch {
	case pr != nil:
		branch = pr.Head + " → " + pr.Base
	case rv != nil:
		branch = rv.Branch
		if rv.Old == "" {
			branch += styleDim.Render(" · new branch")
		}
	}
	if branch != "" {
		lines = append(lines, fact("Branch", branch))
	}
	if rv != nil {
		old := "∅"
		if rv.Old != "" {
			old = shortSHA(rv.Old)
		}
		lines = append(lines, fact("Change", fmt.Sprintf("%s → %s · %d %s ", old, shortSHA(rv.New), rv.Files, plural(rv.Files, "file", "files"))+
			styleAdded.Render(fmt.Sprintf("+%d", rv.Additions))+" "+styleFailed.Render(fmt.Sprintf("−%d", rv.Deletions))))
	}
	switch {
	case pr != nil:
		lines = append(lines, "")
		prose("The push is already on the forge. Approving opens this pull request.")
	default:
		lines = append(lines, "")
		prose("Nothing reaches the forge until you approve; the agent sees a rejection on its next fetch.")
		if rv != nil && rv.Upstream != "" {
			prose("Approving pushes it " + rv.Upstream + ".")
		}
	}
	if rv != nil {
		lines = append(lines, m.pullRequestLines(a)...)
	}

	if pr != nil {
		lines = append(lines, "", styleBold.Render("Pull request"), "  "+pr.Title)
		for _, l := range wrapText(pr.Body, w-4) {
			lines = append(lines, "    "+l)
		}
	}
	if rv != nil && rv.Forced {
		n := len(rv.Dropped) + rv.MoreDropped
		lines = append(lines, "", styleFailed.Render("Rewrites history")+styleBold.Render(fmt.Sprintf(" · drops %d %s now on the forge", n, plural(n, "commit", "commits"))))
		for _, c := range rv.Dropped {
			right := styleDim.Render(c.Author + " · " + age(m.now.Sub(c.When)))
			subject := c.Subject
			if c.ReplacedBy != "" {
				subject += styleDim.Render(" → " + shortSHA(c.ReplacedBy))
			}
			lines = append(lines, spread("  "+styleFailed.Render("−")+" "+styleDim.Render(shortSHA(c.SHA))+" "+subject, right, w))
		}
		if rv.MoreDropped > 0 {
			lines = append(lines, "  "+styleDim.Render(fmt.Sprintf("and %d more", rv.MoreDropped)))
		}
		lines = append(lines, "  "+styleDim.Render(tipFilesLine(rv)))
		lines = append(lines, "  "+styleDim.Render("Studio pushes with a lease on "+shortSHA(rv.Old)+": if the branch moved on the forge since, the push is refused."))
	}
	if rv != nil {
		n := len(rv.Commits) + rv.MoreCommits
		commits := styleBold.Render(fmt.Sprintf("Commits (%d)", n))
		if rv.BaseBranch != "" && rv.Base != "" && (rv.Forced || rv.Old == "") {
			commits += styleDim.Render(" on " + rv.BaseBranch + "'s tip " + shortSHA(rv.Base))
		}
		lines = append(lines, "", commits)
		for _, c := range rv.Commits {
			right := styleDim.Render(c.Author + " · " + age(m.now.Sub(c.When)))
			lines = append(lines, spread("  "+styleDim.Render(shortSHA(c.SHA))+" "+c.Subject, right, w))
			if body := strings.TrimSpace(c.Body); body != "" {
				for _, l := range wrapText(body, w-10) {
					lines = append(lines, "          "+styleDim.Render(l))
				}
			}
		}
		if rv.MoreCommits > 0 {
			lines = append(lines, "  "+styleDim.Render(fmt.Sprintf("and %d more", rv.MoreCommits)))
		}
		head := styleBold.Render("Diff")
		if rv.DiffTruncated {
			head += styleDim.Render(" · truncated")
		}
		lines = append(lines, "", head)
		if rv.Diff == "" {
			lines = append(lines, "  "+styleDim.Render("No changes."))
		}
		if rv.Diff != "" {
			diff, files, refs := m.diffLines(rv.Diff, w, side)
			for i := range files {
				files[i].line += len(lines)
			}
			return append(lines, diff...), files, append(make([]diffRef, len(lines)), refs...)
		}
	}
	if rv == nil && pr == nil {
		lines = append(lines, "", styleDim.Render("Studio has no review of this push."))
	}
	return lines, nil, nil
}

// changeStrip is the review's summary: the files, the lines added and removed, and their share
// as a bar.
func (m *app) changeStrip(files, adds, dels int) string {
	const w = 15
	n := 0
	if adds+dels > 0 {
		n = int(float64(adds) / float64(adds+dels) * w)
		if adds > 0 && n == 0 {
			n = 1
		}
	}
	return fmt.Sprintf("%d %s  ", files, plural(files, "file", "files")) + m.pal.added.Render(fmt.Sprintf("+%d", adds)) + " " +
		m.pal.removed.Render(fmt.Sprintf("−%d", dels)) + "  " + m.pal.added.Render(strings.Repeat("█", n)) +
		m.pal.removed.Render(strings.Repeat("▒", w-n))
}

// diffLines lays out a unified diff in w cells, as it comes or with its hunks side by side, and
// says where each file starts in it and how many lines it adds and removes, and what each line
// laid out is, for a comment on it.
func (m *app) diffLines(diff string, w int, side bool) ([]string, []diffFile, []diffRef) {
	var out []string
	var files []diffFile
	var refs []diffRef
	emit := func(s string, ref diffRef) {
		out = append(out, s)
		refs = append(refs, ref)
	}
	half := max((w-1)/2, 12)
	num := func(n int) string { return styleDim.Render(fmt.Sprintf("%4d ", n)) }
	added, removed := styleAdded, styleFailed
	if !m.look.plain {
		added, removed = m.pal.added, m.pal.removed
	}
	var dels, adds []string
	var delRefs, addRefs []diffRef
	oldN, newN := 0, 0
	file := ""
	// flush pairs the removed lines of a run with the added ones, row by row, and marks the words
	// each pair changes: side by side, or the removed lines above the added ones. A row side by
	// side is its added line, for a comment, when it has one.
	flush := func() {
		left, right := pairedLines(dels, adds, removed, added)
		if !side {
			for i, l := range left {
				emit(removed.Render("-")+l, delRefs[i])
			}
			for i, l := range right {
				emit(added.Render("+")+l, addRefs[i])
			}
			dels, adds, delRefs, addRefs = nil, nil, nil, nil
			return
		}
		for i := range max(len(left), len(right)) {
			l, r := strings.Repeat(" ", half), ""
			var ref diffRef
			if i < len(left) {
				l = num(delRefs[i].line) + fitStyled(left[i], half-5)
				ref = delRefs[i]
			}
			if i < len(right) {
				r = num(addRefs[i].line) + fitStyled(right[i], half-5)
				left := ref.raw
				ref = addRefs[i]
				ref.left = left
			}
			emit(l+styleDim.Render("│")+r, ref)
		}
		dels, adds, delRefs, addRefs = nil, nil, nil, nil
	}
	hunk := false
	for raw, l := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
		if strings.HasPrefix(l, "diff --git") {
			flush()
			hunk = false
			path := strings.TrimPrefix(l, "diff --git ")
			if i := strings.LastIndex(l, " b/"); i >= 0 {
				path = l[i+3:]
			}
			file = path
			files = append(files, diffFile{path: path, line: len(out)})
		}
		if strings.HasPrefix(l, "@@") {
			hunk = true
			_, _ = fmt.Sscanf(l, "@@ -%d", &oldN)
			if i := strings.Index(l, " +"); i >= 0 {
				_, _ = fmt.Sscanf(l[i+2:], "%d", &newN)
			}
		}
		if f := len(files) - 1; f >= 0 && hunk {
			switch {
			case strings.HasPrefix(l, "+"):
				files[f].adds++
			case strings.HasPrefix(l, "-"):
				files[f].dels++
			}
		}
		// A line of a hunk is a line of the file, numbered in the new file or, removed, in the
		// old one; its code is what follows its mark, as the web quotes it.
		var ref diffRef
		if hunk && !strings.HasPrefix(l, "@@") && !strings.HasPrefix(l, "\\") {
			ref = diffRef{file: file, raw: raw + 1, code: strings.TrimSpace(l[min(len(l), 1):])}
			switch {
			case strings.HasPrefix(l, "+"):
				ref.line = newN
				newN++
			case strings.HasPrefix(l, "-"):
				ref.line, ref.removed = oldN, true
				oldN++
			default:
				ref.line, ref.old = newN, oldN
				oldN++
				newN++
			}
		}
		// The plain look shows the diff as it comes; the visual one marks changed words.
		if !hunk || (!side && m.look.plain) {
			flush()
			emit(diffLine(l, added, removed), ref)
			continue
		}
		text := strings.ReplaceAll(l, "\t", "    ")
		switch {
		case !side && !strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "-"):
			flush()
			emit(diffLine(l, added, removed), ref)
		case strings.HasPrefix(l, "@@"):
			flush()
			emit(styleAccent.Render(clip(text, w)), ref)
		case strings.HasPrefix(l, "+"):
			adds, addRefs = append(adds, text[1:]), append(addRefs, ref)
		case strings.HasPrefix(l, "-"):
			dels, delRefs = append(dels, text[1:]), append(delRefs, ref)
		case strings.HasPrefix(l, "\\"):
			flush()
			emit(styleDim.Render(text), ref)
		default:
			flush()
			text = strings.TrimPrefix(text, " ")
			emit(num(ref.old)+fit(text, half-5)+styleDim.Render("│")+num(ref.line)+fit(text, half-5), ref)
		}
	}
	flush()
	return out, files, refs
}

// diffLine colors one line of a unified diff, as the web's diff view does: added lines in
// added's style, removed ones in removed's.
func diffLine(l string, added, removed lipgloss.Style) string {
	l = strings.ReplaceAll(l, "\t", "    ")
	switch {
	case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
		return styleDim.Render(l)
	case strings.HasPrefix(l, "+"):
		return added.Render(l)
	case strings.HasPrefix(l, "-"):
		return removed.Render(l)
	case strings.HasPrefix(l, "@@"):
		return styleAccent.Render(l)
	case strings.HasPrefix(l, "diff --git"):
		return styleBold.Render(l)
	}
	return l
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// reviewPlace is a review place in w cells and h rows: the review from the scroll position, with
// the file list beside it on a wide terminal.
func (m *app) reviewPlace(w, h int) []string {
	a, ok := m.reviewByID(m.here.review)
	if !ok {
		return []string{styleDim.Render("That review is gone.")}
	}
	m.reviewOn(a)
	lines := m.pagerLines(m.reviewWidth(w), m.sideBySide(w))
	p := &m.pager
	p.scroll = min(max(p.scroll, 0), max(len(lines)-h, 0))
	view := lines[p.scroll:min(p.scroll+h, len(lines))]
	if !m.pagerSplit(w) {
		return view
	}
	listW := pagerListWidth(w)
	return joinPanes(m.fileList(listW, h), view, listW, h)
}

// fileList is the review's files in w cells: the one in view under the accent's rule, each with
// its lines added and removed as a small bar.
func (m *app) fileList(w, h int) []string {
	files := m.pagerFiles()
	lines := []string{styleDim.Render(fmt.Sprintf("FILES  %d", len(files)))}
	cur := m.currentFile()
	most := 1
	for _, f := range files {
		most = max(most, f.adds+f.dels)
	}
	const barW = 6
	rows := max(h-1, 1)
	offset := 0
	if cur >= rows {
		offset = cur - rows + 1
	}
	for i := offset; i < len(files) && len(lines) < h; i++ {
		f := files[i]
		m.hitRow(len(lines), 0, w, rowFile, i)
		name := ansi.TruncateLeft(f.path, max(lipgloss.Width(f.path)-(w-3-barW-1), 0), "…")
		if i == cur {
			name = styleBold.Render(name)
		}
		lines = append(lines, m.cursorMark(i == cur)+fitStyled(name, w-3-barW-1)+" "+m.fileBar(f, most, barW))
	}
	return lines
}

// fileBar is a file's lines added and removed as a bar of at most w cells, scaled to the file
// that changes most.
func (m *app) fileBar(f diffFile, most, w int) string {
	total := f.adds + f.dels
	if total == 0 {
		return strings.Repeat(" ", w)
	}
	cells := max(int(float64(total)/float64(most)*float64(w)+0.5), 1)
	plus := int(float64(cells)*float64(f.adds)/float64(total) + 0.5)
	if f.adds > 0 && plus == 0 {
		plus = 1
	}
	if f.dels > 0 && plus == cells && cells > 1 {
		plus--
	}
	minus := cells - plus
	return m.pal.added.Render(strings.Repeat("+", plus)) + m.pal.removed.Render(strings.Repeat("−", minus)) +
		strings.Repeat(" ", w-cells)
}

// reviewPlaceKey answers the keys of a review place: esc goes back, j and k scroll as the arrows
// do, and the rest scroll the review and decide it.
func (m *app) reviewPlaceKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	a, ok := m.reviewByID(m.here.review)
	switch {
	case key.Matches(msg, keyBack):
		return m, m.back()
	case key.Matches(msg, keyHelp):
		m.openHelp()
		return m, nil
	case !ok:
		return m, nil
	}
	m.reviewOn(a)
	switch msg.String() {
	case "j":
		msg = tea.KeyPressMsg{Code: tea.KeyDown}
	case "k":
		msg = tea.KeyPressMsg{Code: tea.KeyUp}
	}
	w, side := m.reviewLayout()
	lines := m.pagerLines(w, side)
	if scrollKey(msg, &m.pager.scroll, len(lines), m.pager.files, m.bodyRows()) {
		return m, nil
	}
	return m, m.reviewKey(msg)
}

// reviewKey decides the review on show while it waits: approve and push or open the pull
// request, force-push, ask for changes, reject or ignore. p says whether approving opens the
// pull request too, o opens it after, and v turns side by side off and on.
func (m *app) reviewKey(msg tea.KeyPressMsg) tea.Cmd {
	p := &m.pager
	a := p.approval
	if a.Git == nil {
		return nil
	}
	switch {
	case key.Matches(msg, keyPush, keyForcePush, keyReject, keyIgnore, keyChanges) && !gitPending(a):
		m.setNotice(gitDecidedText(a), false)
	case key.Matches(msg, keySide):
		p.unified = !p.unified
		m.changes.unified = p.unified
	case key.Matches(msg, keyTogglePR) && a.Git.Review != nil && a.Git.Review.PullRequest != nil && gitPending(a):
		p.openPR = !p.openPR
		p.lines = nil
	case key.Matches(msg, keyOpenLater) && canOpenLater(a):
		return tea.Batch(m.openPullRequest(a), m.decided())
	case key.Matches(msg, keyPush) && forced(a):
		m.setNotice("The push rewrites "+gitBranch(a)+": F force-pushes it.", false)
	case key.Matches(msg, keyPush, keyForcePush) && (forced(a) == key.Matches(msg, keyForcePush)):
		return tea.Batch(m.approvePush(a, p.openPR), m.decided())
	case key.Matches(msg, keyChanges) && a.Git.PullRequest == nil:
		m.askChanges(a)
	case key.Matches(msg, keyReject):
		return tea.Batch(m.decide(card{approvals: []api.ApprovalView{a}}, Decision{Action: "deny", Scope: "sandbox"}, "Rejected", gitWhat(a)), m.decided())
	case key.Matches(msg, keyIgnore):
		return tea.Batch(m.decide(card{approvals: []api.ApprovalView{a}}, Decision{Action: "dismiss", Scope: "sandbox"}, "Ignored", gitWhat(a)), m.decided())
	}
	return nil
}

// approvePush approves a push, with its pull request when openPR says so, or opens a pull
// request.
func (m *app) approvePush(a api.ApprovalView, openPR bool) tea.Cmd {
	if a.Git.PullRequest != nil {
		return m.decide(card{approvals: []api.ApprovalView{a}}, Decision{Action: "allow", Scope: "sandbox"}, "Opening", "the pull request")
	}
	d := Decision{Action: "allow", Scope: "sandbox", Force: forced(a)}
	what := "the push of " + gitBranch(a)
	if a.Git.Review != nil && a.Git.Review.PullRequest != nil {
		d.PullRequest = &PullRequestChoice{Open: openPR}
		if openPR {
			// As it is shown: the agent may propose other words meanwhile.
			pr := *a.Git.Review.PullRequest
			d.PullRequest.Title, d.PullRequest.Body, d.PullRequest.Base = pr.Title, &pr.Body, pr.Base
			what += " with its pull request"
		}
	}
	return m.decide(card{approvals: []api.ApprovalView{a}}, d, "Approved", what)
}

// askChanges asks what the agent should change, and then rejects the push with it as the note,
// the comments on its lines after it. For a teammate's sandbox the note also goes to a new chat
// there, as the web's review does by default, so the agent picks it up and pushes again.
func (m *app) askChanges(a api.ApprovalView) {
	who := firstNonEmpty(a.Git.Push.TeammateName, "the agent")
	var comments []lineComment
	if takesComments(a) {
		comments = m.changes.comments[a.ID]
	}
	label := "What should " + who + " change? "
	switch n := len(comments); {
	case n == 1:
		label += "The comment on a line goes with it. "
	case n > 1:
		label += fmt.Sprintf("The %d comments on lines go with it. ", n)
	}
	m.ask(&linePrompt{
		label: label,
		enter: keySendNote,
		submit: func(text string) (string, tea.Cmd) {
			note := composeNote(text, comments)
			switch {
			case note == "":
				return "say what to change", nil
			case len(note) > maxNote:
				return "the note and comments are too long: shorten them", nil
			}
			return "", tea.Batch(m.requestChanges(a, note), m.decided())
		},
	})
}

// requestChanges rejects a push with a note, and sends the note to a new chat in its sandbox when
// a teammate pushed it.
func (m *app) requestChanges(a api.ApprovalView, note string) tea.Cmd {
	ctx, client := m.ctx, m.client
	toChat := a.Git.Push.TeammateName != ""
	return func() tea.Msg {
		rctx, cancel := requestContext(ctx)
		defer cancel()
		if _, err := client.Decide(rctx, a.EnvironmentID, a.ID, Decision{Action: "deny", Scope: "sandbox", Note: note}); err != nil {
			return actionDone{err: fmt.Errorf("could not decide: %w", err)}
		}
		if !toChat {
			return actionDone{done: "Asked for changes on " + gitBranch(a) + ".", sent: a.ID}
		}
		path := "/api/environments/" + a.EnvironmentID + "/approvals/" + a.ID + "/feedback"
		if err := client.Do(rctx, http.MethodPost, path, map[string]any{"note": note, "newChat": true}, nil); err != nil {
			return actionDone{err: fmt.Errorf("rejected the push, but could not send the note: %w", err), sent: a.ID}
		}
		return actionDone{done: "Asked " + a.Git.Push.TeammateName + " for changes on " + gitBranch(a) + " in a new thread.", sent: a.ID}
	}
}

// gitBranch is the branch a git approval pushes.
func gitBranch(a api.ApprovalView) string {
	if a.Git.Review != nil && a.Git.Review.Branch != "" {
		return a.Git.Review.Branch
	}
	return strings.TrimPrefix(a.Git.Push.Ref, "refs/heads/")
}

// forced says whether a git approval is a push that rewrites its branch.
func forced(a api.ApprovalView) bool {
	return a.Git.PullRequest == nil && a.Git.Review != nil && a.Git.Review.Forced
}

// gitWhat names a git approval in a notice.
func gitWhat(a api.ApprovalView) string {
	if a.Git.PullRequest != nil {
		return "the pull request"
	}
	return "the push of " + gitBranch(a)
}

// reviewBindings are the keys that decide the review on show, for the key bar.
func (m *app) reviewBindings() []key.Binding {
	approve := keyPush
	if m.pager.approval.Git.PullRequest != nil {
		approve = keyOpenPR
	} else if forced(m.pager.approval) {
		approve = keyForcePush
	}
	a := m.pager.approval
	bindings := []key.Binding{approve, keyChanges, keyReject, keyIgnore}
	switch {
	case a.Git.PullRequest != nil:
		bindings = []key.Binding{approve, keyReject, keyIgnore}
	case a.Git.Review != nil && a.Git.Review.PullRequest != nil:
		bindings = []key.Binding{approve, keyTogglePR, keyChanges, keyReject, keyIgnore}
	}
	if !gitPending(a) {
		bindings = nil
		if canOpenLater(a) {
			bindings = []key.Binding{keyOpenLater}
		}
	}
	return bindings
}

// reviewPlaceBindings are the keys of a review place.
func (m *app) reviewPlaceBindings() []key.Binding {
	if a, ok := m.reviewByID(m.here.review); ok {
		m.reviewOn(a)
	}
	bindings := append(m.reviewBindings(), keyScrollBar)
	if !m.look.plain && len(m.pagerFiles()) > 1 {
		bindings = append(bindings, keyFilesBar)
	}
	if !m.look.plain && m.mainW() >= sideWidth {
		bindings = append(bindings, keySide)
	}
	return append(bindings, keyBack, keyHelp)
}

// isGit reports whether an approval is a push or pull request a review shows.
func isGit(a api.ApprovalView) bool {
	return strings.HasPrefix(a.Kind, "git.") && a.Git != nil
}

// defaultOpenPR is whether approving a push opens its pull request unless p says otherwise:
// for a new branch or when the agent wrote one, as the web's review has it.
func defaultOpenPR(a api.ApprovalView) bool {
	return a.Git != nil && a.Git.Review != nil && a.Git.Review.PullRequest != nil &&
		(a.Git.Review.Old == "" || a.Git.Review.PullRequestWritten)
}

// canOpenLater reports whether a decided push can still have its pull request opened: it was
// pushed without one, or the one it proposed was not opened.
func canOpenLater(a api.ApprovalView) bool {
	if a.Git == nil || a.Git.Review == nil || a.Git.Review.PullRequest == nil || gitPending(a) {
		return false
	}
	p := a.Git.Push
	return p.State == "pushed" && p.PRURL == "" && (p.PRApprovalID == "" || p.PRResult != "")
}

// pullRequestLines are the pull request a push comes with: the one it would open, with
// whether approving opens it, the open one it updates, or the one it opened.
func (m *app) pullRequestLines(a api.ApprovalView) []string {
	rv, p := a.Git.Review, a.Git.Push
	switch {
	case p.PRURL != "" && p.PRResult == "updated":
		return []string{"", styleBold.Render("Pull request"), "  updated " + p.PRURL}
	case p.PRURL != "":
		return []string{"", styleBold.Render("Pull request"), "  opened " + p.PRURL}
	case rv.OpenPullRequest != "":
		return []string{"", styleBold.Render("Pull request"), "  the push updates the open one: " + rv.OpenPullRequest}
	case rv.PullRequest == nil:
		return nil
	case gitPending(a):
		box, how := "[ ]", styleDim.Render("approving only pushes · p opens it too")
		if m.pager.openPR {
			box, how = "[x]", styleDim.Render("approving opens it · p only pushes")
		}
		lines := []string{"", styleBold.Render("Pull request"),
			"  " + box + " into " + rv.PullRequest.Base + ": " + rv.PullRequest.Title, "      " + how}
		if m.pager.openPR && rv.PullRequestWritten && rv.PullRequest.Body != "" {
			for _, l := range wrapText(rv.PullRequest.Body, max(20, m.width-8)) {
				lines = append(lines, "      "+l)
			}
		}
		return lines
	case canOpenLater(a):
		why := "pushed without it"
		if p.PRResult != "" {
			why = oneLine(p.PRResult)
		}
		return []string{"", styleBold.Render("Pull request"), "  " + styleDim.Render(why+" · o opens it: ") + rv.PullRequest.Title}
	}
	return nil
}

// openPullRequest opens the pull request of a push approved without one.
func (m *app) openPullRequest(a api.ApprovalView) tea.Cmd {
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		rctx, cancel := requestContext(ctx)
		defer cancel()
		if err := client.OpenPullRequest(rctx, a.EnvironmentID, a.ID); err != nil {
			return actionDone{err: fmt.Errorf("could not open the pull request: %w", err)}
		}
		return actionDone{done: "Opened the pull request of " + gitBranch(a) + "."}
	}
}

// tipFilesLine says how a rewritten branch's new tip differs from the one it replaces.
func tipFilesLine(rv *gitreview.PushReview) string {
	if len(rv.TipFiles) == 0 {
		return "The new tip has the same files as the one it replaces."
	}
	files := strings.Join(rv.TipFiles, ", ")
	if rv.MoreTipFiles > 0 {
		files += fmt.Sprintf(" and %d more", rv.MoreTipFiles)
	}
	return "The tips differ in " + files + "."
}

// gitPending reports whether a review can still be decided.
func gitPending(a api.ApprovalView) bool {
	return a.Status == "" || a.Status == "pending"
}

// gitDecidedText says how a review on show was decided, for the notice line.
func gitDecidedText(a api.ApprovalView) string {
	return "Decided: " + strings.ToLower(firstNonEmpty(a.Git.Push.State, a.Status)) + "."
}
