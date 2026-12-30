package ui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/files"
)

// The file browser: this machine on the left, a container on the right,
// keyed like TideFTP. Everything below goes through files.FS; this file
// holds the state and the background commands, files_keys.go the keys and
// files_render.go the drawing.

const (
	filesLeft  = 0
	filesRight = 1

	filesListTimeout = 15 * time.Second
	filesOpTimeout   = 30 * time.Minute // a big directory over SSH takes a while
	filesSwapTimeout = 2 * time.Minute  // renames in one folder, then deleting the original
	filesPreviewMax  = 1 << 20
	filesEditMax     = 4 << 20
)

// newLocalFS builds the left pane's filesystem; tests replace it.
var newLocalFS = func() files.FS { return files.NewLocalFS("") }

// containerFSOpener is implemented by providers that supply their own
// container filesystem (the demo provider, with an in-memory tree).
type containerFSOpener interface {
	OpenContainerFS(domain.Container) files.FS
}

type filesSort int

const (
	filesSortName filesSort = iota
	filesSortSize
	filesSortTime
)

func (s filesSort) String() string {
	switch s {
	case filesSortSize:
		return "size"
	case filesSortTime:
		return "modified"
	}
	return "name"
}

type filesPane struct {
	fs       files.FS
	dir      string
	all      []files.Entry
	partial  bool
	cursor   int
	selected map[string]bool
	loading  bool
	err      string
	filter   string
	listID   uint64
}

type filesPromptKind int

const (
	filesPromptNone filesPromptKind = iota
	filesPromptRename
	filesPromptMkdir
	filesPromptNewFile
	filesPromptPath
	filesPromptFilter
	filesPromptChmod
	filesPromptChown
)

type filesPrompt struct {
	kind  filesPromptKind
	text  string
	old   string // the entry being renamed
	pane  int
	title string
	// fs and dir are where a rename, new folder or new file happens, fixed
	// when the prompt opens: a listing can move the pane while it's open.
	fs  files.FS
	dir string
	// items and recursive belong to the chmod/chown prompts: what to
	// change, and whether a folder's contents change too (Tab toggles it
	// when any item is a folder).
	items      []filesItem
	recursive  bool
	canRecurse bool
}

type filesOpKind int

const (
	filesOpCopy filesOpKind = iota
	filesOpMove
)

type filesResolution int

const (
	filesPending filesResolution = iota
	filesProceed
	filesReplace
	filesSkip
	filesKeepBoth
)

type filesItem struct {
	src   string
	name  string
	isDir bool
}

// filesOp is a copy or move of one or more items into a directory, on the
// same side or across.
type filesOp struct {
	kind       filesOpKind
	src, dst   files.FS
	dstDir     string
	items      []filesItem
	exists     []bool
	samePath   []bool
	resolution []filesResolution
	ask        int // index of the conflict being asked about
	reload     [2]bool
	// trash is what a replace couldn't delete from dst; a retry as root
	// deletes it first.
	trash []string
	// placed is the destination name of an item that was copied but whose
	// source couldn't be removed; a retry only removes the source.
	placed string
}

func (op *filesOp) verb() string {
	if op.kind == filesOpMove {
		return "move"
	}
	return "copy"
}

func (op *filesOp) sameFS() bool { return op.src == op.dst }

// filesClip is the y/x clipboard: paths on one side, to paste anywhere.
type filesClip struct {
	fs    files.FS
	pane  int
	items []filesItem
	cut   bool
}

// filesProgress is shared with the running transfer, which updates it from
// its own goroutine; the status pulse redraws it.
type filesProgress struct {
	done, total atomic.Int64
	label       atomic.Value // string
}

type filesPreview struct {
	title  string
	lines  []string
	scroll int
	note   string
}

type filesEdit struct {
	fs       files.FS
	path     string
	temp     string
	original []byte
	pending  []byte // edited contents awaiting an overwrite confirm
}

type filesState struct {
	epoch    uint64
	nextList uint64
	// previewID is the newest preview request; an older one's answer is
	// dropped, so a slow file can't replace the one asked for last.
	previewID  uint64
	container  domain.Container
	panes      [2]filesPane
	active     int
	showHidden bool
	sort       filesSort
	reverse    bool

	prompt   filesPrompt
	deleting []filesItem // non-nil while the delete confirm is open
	conflict *filesOp
	preview  *filesPreview
	edit     *filesEdit // set while an edit's overwrite confirm is open
	retry    *filesRetry
	help     bool
	clip     *filesClip

	busy     bool
	cancel   context.CancelFunc
	progress *filesProgress
}

// filesRetry is the open "permission denied: retry as root?" question. A
// single operation retries through simple; a copy or move resumes op from
// the item that failed.
type filesRetry struct {
	label  string
	err    string
	simple tea.Cmd
	op     *filesOp
	from   int
}

// --- Messages --------------------------------------------------------------

type filesListedMsg struct {
	epoch   uint64
	id      uint64
	pane    int
	dir     string
	listing files.Listing
	err     error
	focus   string // entry name to put the cursor on
}

type filesPlanMsg struct {
	epoch uint64
	op    *filesOp
	err   error
}

type filesOpDoneMsg struct {
	epoch  uint64
	label  string
	err    error
	reload [2]bool
	focus  string
	// retry, or retryOp from retryFrom, runs the failed work again as
	// root; set only for a permission error on a side that can.
	retry     tea.Cmd
	retryOp   *filesOp
	retryFrom int
}

type filesPreviewMsg struct {
	epoch uint64
	id    uint64
	title string
	data  []byte
	err   error
}

type filesEditReadyMsg struct {
	epoch uint64
	edit  *filesEdit
	err   error
}

type filesEditedMsg struct {
	epoch uint64
	edit  *filesEdit
	err   error
}

// --- Opening ---------------------------------------------------------------

// openFilesBrowser opens the browser on the selected container.
func (m Model) openFilesBrowser() (tea.Model, tea.Cmd) {
	row := m.currentRow()
	if row == nil || row.container == nil {
		m.status, m.statusErr = "files: select a container first", true
		return m, nil
	}
	ctr := *row.container
	if m.selected != nil && m.selected.ID == ctr.ID {
		ctr = *m.selected // the detailed copy carries WorkingDir
	}
	var right files.FS
	switch provider := m.provider.(type) {
	case containerFSOpener:
		right = provider.OpenContainerFS(ctr)
	case app.ContainerFiles:
		cfs := files.NewContainerFS(provider, ctr, ctr.WorkingDir)
		cfs.SetUploadOwner(m.settings.UploadOwner)
		right = cfs
	default:
		m.status, m.statusErr = "files: this system can't reach container files", true
		return m, nil
	}
	left := newLocalFS()
	m.filesUI = filesState{
		epoch:     m.filesUI.epoch + 1,
		container: ctr,
		panes: [2]filesPane{
			{fs: left, dir: left.Home(), loading: true},
			{fs: right, dir: right.Home(), loading: true},
		},
		active:   filesRight,
		progress: &filesProgress{},
	}
	m.overlay = overlayFiles
	m.status, m.statusErr = "files: "+ctr.DisplayName(), false
	return m, tea.Batch(m.filesListCmd(filesLeft, left.Home(), ""), m.filesPrepareAndListCmd(right))
}

// filesPrepareAndListCmd detects a container's tools (with a timeout)
// before its first listing, so Caps never blocks the UI.
func (m *Model) filesPrepareAndListCmd(f files.FS) tea.Cmd {
	epoch, dir, id := m.filesUI.epoch, f.Home(), m.nextListID(filesRight)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), filesListTimeout)
		defer cancel()
		if preparer, ok := f.(interface{ Prepare(context.Context) }); ok {
			preparer.Prepare(ctx)
		}
		listing, err := f.List(ctx, dir)
		if err != nil && dir != "/" && files.IsNotExist(err) {
			// The working directory doesn't exist: start at the root.
			dir = "/"
			listing, err = f.List(ctx, dir)
		}
		return filesListedMsg{epoch: epoch, id: id, pane: filesRight, dir: dir, listing: listing, err: err}
	}
}

// nextListID marks pane's newest listing request and returns its ID, so a
// slower answer from an earlier request can't replace the folder the user
// has already moved on to.
func (m *Model) nextListID(pane int) uint64 {
	m.filesUI.nextList++
	m.filesUI.panes[pane].listID = m.filesUI.nextList
	return m.filesUI.nextList
}

func (m *Model) filesListCmd(pane int, dir, focus string) tea.Cmd {
	f, epoch, id := m.filesUI.panes[pane].fs, m.filesUI.epoch, m.nextListID(pane)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), filesListTimeout)
		defer cancel()
		listing, err := f.List(ctx, dir)
		return filesListedMsg{epoch: epoch, id: id, pane: pane, dir: dir, listing: listing, err: err, focus: focus}
	}
}

func (m *Model) closeFilesBrowser() {
	if m.filesUI.cancel != nil {
		m.filesUI.cancel()
	}
	m.filesUI = filesState{epoch: m.filesUI.epoch + 1}
	m.overlay = overlayNone
}

// --- Pane contents ---------------------------------------------------------

// parentEntry is the ".." row shown above a directory's contents.
var parentEntry = files.Entry{Name: "..", Kind: files.KindDir}

// visible returns the rows a pane shows: "..", then the filtered, sorted
// entries, directories first.
func (s filesState) visible(pane int) []files.Entry {
	p := s.panes[pane]
	var out []files.Entry
	if p.fs != nil && p.fs.Parent(p.dir) != p.dir {
		out = append(out, parentEntry)
	}
	filter := strings.ToLower(p.filter)
	var shown []files.Entry
	for _, entry := range p.all {
		if !s.showHidden && entry.Hidden() {
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(entry.Name), filter) {
			continue
		}
		shown = append(shown, entry)
	}
	sort.SliceStable(shown, func(i, j int) bool {
		a, b := shown[i], shown[j]
		if a.Openable() != b.Openable() {
			return a.Openable()
		}
		less := strings.ToLower(a.Name) < strings.ToLower(b.Name)
		switch s.sort {
		case filesSortSize:
			if a.Size != b.Size {
				less = a.Size < b.Size
			}
		case filesSortTime:
			if !a.Modified.Equal(b.Modified) {
				less = a.Modified.Before(b.Modified)
			}
		}
		if s.reverse {
			return !less
		}
		return less
	})
	return append(out, shown...)
}

func (s filesState) cursorEntry(pane int) (files.Entry, bool) {
	rows := s.visible(pane)
	cursor := s.panes[pane].cursor
	if cursor < 0 || cursor >= len(rows) {
		return files.Entry{}, false
	}
	return rows[cursor], true
}

// targets returns the items an action applies to on a pane: the selection
// if there is one, otherwise the entry under the cursor ("..", never).
func (s filesState) targets(pane int) []filesItem {
	p := s.panes[pane]
	var items []filesItem
	if len(p.selected) > 0 {
		for _, entry := range s.visible(pane) {
			if p.selected[entry.Name] && entry.Name != ".." {
				items = append(items, filesItem{src: p.fs.Join(p.dir, entry.Name), name: entry.Name, isDir: entry.IsDir()})
			}
		}
		return items
	}
	if entry, ok := s.cursorEntry(pane); ok && entry.Name != ".." {
		items = append(items, filesItem{src: p.fs.Join(p.dir, entry.Name), name: entry.Name, isDir: entry.IsDir()})
	}
	return items
}

func (m *Model) filesMoveCursor(delta int) {
	pane := &m.filesUI.panes[m.filesUI.active]
	rows := len(m.filesUI.visible(m.filesUI.active))
	pane.cursor = clamp(pane.cursor+delta, 0, max(0, rows-1))
}

func (m *Model) filesSetCursorTo(pane int, name string) {
	for i, entry := range m.filesUI.visible(pane) {
		if entry.Name == name {
			m.filesUI.panes[pane].cursor = i
			return
		}
	}
	rows := len(m.filesUI.visible(pane))
	m.filesUI.panes[pane].cursor = clamp(m.filesUI.panes[pane].cursor, 0, max(0, rows-1))
}

// filesNavigate lists dir on the active pane; focus names the entry to put
// the cursor on (the folder just left, when going up).
func (m *Model) filesNavigate(dir, focus string) tea.Cmd {
	pane := &m.filesUI.panes[m.filesUI.active]
	pane.loading = true
	return m.filesListCmd(m.filesUI.active, pane.fs.Clean(dir), focus)
}

func (m *Model) filesReload(pane int) tea.Cmd {
	p := m.filesUI.panes[pane]
	focus := ""
	if entry, ok := m.filesUI.cursorEntry(pane); ok {
		focus = entry.Name
	}
	m.filesUI.panes[pane].loading = true
	return m.filesListCmd(pane, p.dir, focus)
}

func (m Model) applyFilesListed(msg filesListedMsg) Model {
	pane := &m.filesUI.panes[msg.pane]
	if msg.id != pane.listID {
		return m
	}
	pane.loading = false
	if msg.err != nil {
		pane.err = friendlyFilesError(msg.err)
		m.status, m.statusErr = pane.err, true
		return m
	}
	changed := pane.dir != msg.dir
	pane.dir, pane.all, pane.partial, pane.err = msg.dir, msg.listing.Entries, msg.listing.Partial, ""
	if changed {
		pane.selected, pane.filter, pane.cursor = nil, "", 0
	} else if len(pane.selected) > 0 {
		// Drop selections whose entries are gone.
		present := map[string]bool{}
		for _, entry := range pane.all {
			present[entry.Name] = true
		}
		for name := range pane.selected {
			if !present[name] {
				delete(pane.selected, name)
			}
		}
	}
	if msg.focus != "" {
		m.filesSetCursorTo(msg.pane, msg.focus)
	} else {
		m.filesSetCursorTo(msg.pane, "")
	}
	return m
}

func friendlyFilesError(err error) string {
	var leftover *filesLeftoverError
	switch {
	case errors.As(err, &leftover):
		return friendlyFilesError(leftover.err) + "; " + leftover.note
	case errors.Is(err, files.ErrExists):
		return err.Error()
	case files.IsNotExist(err):
		return "not found: " + strings.TrimSuffix(err.Error(), ": file does not exist")
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case files.IsPermission(err):
		// The container's own message (e.g. "rm: can't remove …:
		// Permission denied"), not the Docker-socket advice
		// friendlyDockerError gives for a daemon permission error.
		return strings.TrimSuffix(err.Error(), ": permission denied")
	}
	return friendlyDockerError(err)
}

// --- Single-item operations ------------------------------------------------

// filesSimpleCmd runs one quick operation on f and reloads the affected
// panes. If it fails with a permission error and f can run as root, the
// result carries a retry that runs it again as root.
func (m Model) filesSimpleCmd(label string, f files.FS, reload [2]bool, focus string, run func(context.Context, files.FS) error) tea.Cmd {
	epoch := m.filesUI.epoch
	var attempt func(target files.FS, canRetry bool) tea.Cmd
	attempt = func(target files.FS, canRetry bool) tea.Cmd {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), filesOpTimeout)
			defer cancel()
			err := run(ctx, target)
			msg := filesOpDoneMsg{epoch: epoch, label: label, err: err, reload: reload, focus: focus}
			if canRetry && files.IsPermission(err) {
				if root, ok := files.AsRoot(target); ok {
					msg.retry = attempt(root, false)
				}
			}
			return msg
		}
	}
	return attempt(f, true)
}

func onlyPane(pane int) [2]bool {
	var reload [2]bool
	reload[pane] = true
	return reload
}

// samePaneFS reports the panes showing the same filesystem, which both
// need a reload after a change to it.
func (s filesState) panesShowing(f files.FS) [2]bool {
	return [2]bool{s.panes[0].fs == f, s.panes[1].fs == f}
}

func (m Model) filesSubmitPrompt() (Model, tea.Cmd) {
	prompt := m.filesUI.prompt
	m.filesUI.prompt = filesPrompt{}
	text := strings.TrimSpace(prompt.text)
	switch prompt.kind {
	case filesPromptChmod, filesPromptChown:
		if text == "" {
			return m, nil
		}
		return m.filesSubmitAttrPrompt(prompt, text)
	case filesPromptFilter:
		m.filesUI.panes[prompt.pane].filter = prompt.text
		m.filesSetCursorTo(prompt.pane, "")
		return m, nil
	case filesPromptPath:
		if text == "" {
			return m, nil
		}
		return m, m.filesNavigate(text, "")
	}
	if text == "" {
		return m, nil
	}
	if strings.ContainsAny(text, `/\`) || text == "." || text == ".." {
		m.status, m.statusErr = "a name can't contain / or be . or ..", true
		return m, nil
	}
	f, target := prompt.fs, prompt.fs.Join(prompt.dir, text)
	reload := m.filesUI.panesShowing(f)
	switch prompt.kind {
	case filesPromptRename:
		if text == prompt.old {
			return m, nil
		}
		from := f.Join(prompt.dir, prompt.old)
		return m, m.filesSimpleCmd("rename "+prompt.old+" → "+text, f, reload, text, func(ctx context.Context, g files.FS) error {
			return g.Rename(ctx, from, target)
		})
	case filesPromptMkdir:
		return m, m.filesSimpleCmd("new folder "+text, f, reload, text, func(ctx context.Context, g files.FS) error { return g.Mkdir(ctx, target) })
	case filesPromptNewFile:
		return m, m.filesSimpleCmd("new file "+text, f, reload, text, func(ctx context.Context, g files.FS) error { return g.CreateFile(ctx, target) })
	}
	return m, nil
}

// filesSubmitAttrPrompt applies a chmod or chown prompt to its items.
func (m Model) filesSubmitAttrPrompt(prompt filesPrompt, text string) (Model, tea.Cmd) {
	f := m.filesUI.panes[prompt.pane].fs
	reload := m.filesUI.panesShowing(f)
	items, recursive := prompt.items, prompt.recursive && prompt.canRecurse
	focus := ""
	if len(items) == 1 {
		focus = items[0].name
	}
	each := func(apply func(context.Context, files.FS, string) error) func(context.Context, files.FS) error {
		return func(ctx context.Context, g files.FS) error {
			for _, item := range items {
				if err := apply(ctx, g, item.src); err != nil {
					return fmt.Errorf("%s: %w", item.name, err)
				}
			}
			return nil
		}
	}
	if prompt.kind == filesPromptChmod {
		mode, ok := files.ParseOctalMode(text)
		if !ok {
			m.status, m.statusErr = "permissions: use octal like 644, 755 or 2775", true
			return m, nil
		}
		label := "permissions " + files.OctalMode(mode) + " on " + filesItemsLabel(items)
		return m, m.filesSimpleCmd(label, f, reload, focus, each(func(ctx context.Context, g files.FS, p string) error {
			return g.Chmod(ctx, p, mode, recursive)
		}))
	}
	if !files.ValidChownSpec(text) {
		m.status, m.statusErr = "owner: use user, user:group or :group (names or numbers)", true
		return m, nil
	}
	label := "owner " + text + " on " + filesItemsLabel(items)
	return m, m.filesSimpleCmd(label, f, reload, focus, each(func(ctx context.Context, g files.FS, p string) error {
		return g.Chown(ctx, p, text, recursive)
	}))
}

func (m Model) filesDeleteCmd(pane int, items []filesItem) tea.Cmd {
	f := m.filesUI.panes[pane].fs
	label := "delete " + filesItemsLabel(items)
	return m.filesSimpleCmd(label, f, m.filesUI.panesShowing(f), "", func(ctx context.Context, g files.FS) error {
		// Stop at the first failure, so a retry as root starts with a
		// clean list (anything already deleted is simply not found).
		for _, item := range items {
			if err := g.Remove(ctx, item.src); err != nil && !files.IsNotExist(err) {
				return fmt.Errorf("%s: %w", item.name, err)
			}
		}
		return nil
	})
}

func filesItemsLabel(items []filesItem) string {
	if len(items) == 1 {
		return items[0].name
	}
	return countLabel(len(items), "item")
}

// --- Copy and move -----------------------------------------------------------

// filesStartOp checks the destination for every item (conflicts, copying
// onto itself) in the background, then asks about conflicts or runs.
func (m Model) filesStartOp(op *filesOp) (Model, tea.Cmd) {
	if len(op.items) == 0 {
		return m, nil
	}
	if op.kind == filesOpMove && !op.src.Caps().Modify {
		m.status, m.statusErr = "move: "+emptyAs(op.src.Caps().Reason, "this side can't delete files"), true
		return m, nil
	}
	op.reload = [2]bool{
		m.filesUI.panes[0].fs == op.dst || (op.kind == filesOpMove && m.filesUI.panes[0].fs == op.src),
		m.filesUI.panes[1].fs == op.dst || (op.kind == filesOpMove && m.filesUI.panes[1].fs == op.src),
	}
	epoch := m.filesUI.epoch
	m.status, m.statusErr = "checking "+op.verb()+" destination…", false
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), filesListTimeout)
		defer cancel()
		op.exists = make([]bool, len(op.items))
		op.samePath = make([]bool, len(op.items))
		op.resolution = make([]filesResolution, len(op.items))
		// Within one side, compare real locations: the destination can be
		// reached through a symlink to the source's own folder. Folders are
		// resolved once each, as that is several round trips in a container.
		realDirs := map[string]string{}
		realPath := func(dir, name string) (string, error) {
			if _, ok := realDirs[dir]; !ok {
				resolved, err := op.src.RealPath(ctx, dir)
				if err != nil {
					return "", err
				}
				realDirs[dir] = resolved
			}
			return op.src.Join(realDirs[dir], name), nil
		}
		for i, item := range op.items {
			dstPath := op.dst.Join(op.dstDir, item.name)
			if op.sameFS() {
				// The item itself may be a link and isn't followed.
				src, err := realPath(op.src.Parent(item.src), op.src.Base(item.src))
				if err != nil {
					return filesPlanMsg{epoch: epoch, err: fmt.Errorf("%s %s: %w", op.verb(), item.name, err)}
				}
				dst, err := realPath(op.dstDir, item.name)
				if err != nil {
					return filesPlanMsg{epoch: epoch, err: fmt.Errorf("%s %s: %w", op.verb(), item.name, err)}
				}
				// Replacing a folder that holds the source would delete the
				// source too, so that counts as the same path.
				if files.Within(op.src, src, dst) {
					op.samePath[i] = true
					op.exists[i] = true
					continue
				}
				if item.isDir && files.Within(op.src, dst, src) {
					return filesPlanMsg{epoch: epoch, err: fmt.Errorf("can't %s %s into itself", op.verb(), item.name)}
				}
			}
			op.exists[i] = files.Exists(ctx, op.dst, dstPath)
		}
		return filesPlanMsg{epoch: epoch, op: op}
	}
}

// filesNextConflict moves to the next unanswered conflict, or runs the op
// when there are none left.
func (m Model) filesNextConflict(op *filesOp) (Model, tea.Cmd) {
	for i := range op.items {
		if op.resolution[i] != filesPending {
			continue
		}
		if !op.exists[i] {
			op.resolution[i] = filesProceed
			continue
		}
		op.ask = i
		m.filesUI.conflict = op
		return m, nil
	}
	m.filesUI.conflict = nil
	return m.filesRunOp(op)
}

// filesResolve answers the current conflict; all applies it to every
// remaining one. Replacing an item with itself isn't possible, so for those
// "replace" means keep both.
func (m Model) filesResolve(choice filesResolution, all bool) (Model, tea.Cmd) {
	op := m.filesUI.conflict
	if op == nil {
		return m, nil
	}
	set := func(i int) {
		c := choice
		if c == filesReplace && op.samePath[i] {
			c = filesKeepBoth
		}
		op.resolution[i] = c
	}
	set(op.ask)
	if all {
		for i := range op.items {
			if op.resolution[i] == filesPending && op.exists[i] {
				set(i)
			}
		}
	}
	return m.filesNextConflict(op)
}

func (m Model) filesRunOp(op *filesOp) (Model, tea.Cmd) { return m.filesRunOpFrom(op, 0) }

// filesRunOpFrom runs op's items from index start on; a retry as root
// resumes at the item that failed.
func (m Model) filesRunOpFrom(op *filesOp, start int) (Model, tea.Cmd) {
	work := 0
	for i, r := range op.resolution {
		if r != filesSkip && i >= start {
			work++
		}
	}
	if work == 0 && len(op.trash) == 0 {
		m.status, m.statusErr = op.verb()+": nothing to do", false
		return m, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), filesOpTimeout)
	progress := &filesProgress{}
	progress.total.Store(-1)
	progress.label.Store(op.verb() + "…")
	m.filesUI.busy, m.filesUI.cancel, m.filesUI.progress = true, cancel, progress
	epoch := m.filesUI.epoch
	label := op.verb() + " " + filesItemsLabel(op.items)
	if m.filesUI.clip != nil && m.filesUI.clip.cut && op.kind == filesOpMove {
		m.filesUI.clip = nil // a cut is pasted once
	}
	return m, func() tea.Msg {
		defer cancel()
		focus, failed, err := runFilesOp(ctx, op, progress, start)
		msg := filesOpDoneMsg{epoch: epoch, label: label, err: err, reload: op.reload, focus: focus}
		if files.IsPermission(err) {
			if root, ok := op.asRoot(); ok {
				msg.retryOp, msg.retryFrom = root, failed
			}
		}
		return msg
	}
}

// asRoot returns a copy of op whose container side(s) run as root, if any
// can.
func (op *filesOp) asRoot() (*filesOp, bool) {
	root := *op
	var srcOK, dstOK bool
	root.src, srcOK = files.AsRoot(op.src)
	if op.sameFS() {
		root.dst, dstOK = root.src, srcOK
	} else {
		root.dst, dstOK = files.AsRoot(op.dst)
	}
	return &root, srcOK || dstOK
}

// runFilesOp performs op's items from start on, stopping at the first
// error. It returns the last item's destination name (for the cursor) and
// the index of the item that failed.
func runFilesOp(ctx context.Context, op *filesOp, progress *filesProgress, start int) (string, int, error) {
	focus := ""
	for len(op.trash) > 0 {
		if err := op.dst.Remove(ctx, op.trash[0]); err != nil && !files.IsNotExist(err) {
			return focus, start, err
		}
		op.trash = op.trash[1:]
	}
	total := 0
	for i, r := range op.resolution {
		if r != filesSkip && i >= start {
			total++
		}
	}
	n := 0
	for i, item := range op.items {
		res := op.resolution[i]
		if res == filesSkip || i < start {
			continue
		}
		n++
		name := item.name
		if res == filesKeepBoth {
			name = files.KeepBothName(ctx, op.dst, op.dstDir, name)
		}
		progress.label.Store(fmt.Sprintf("%s %s (%d/%d)", op.verb(), item.name, n, total))
		progress.done.Store(0)
		progress.total.Store(-1)
		// place puts the item in the destination folder as name.
		place := func(name string) error {
			switch {
			case op.moveInPlace():
				return op.src.Rename(ctx, item.src, op.dst.Join(op.dstDir, name))
			case op.sameFS():
				return op.src.Copy(ctx, item.src, op.dst.Join(op.dstDir, name))
			}
			return files.Transfer(ctx, op.src, item.src, op.dst, op.dstDir, name, func(p files.Progress) {
				progress.done.Store(p.Done)
				progress.total.Store(p.Total)
			})
		}
		var placed bool
		var err error
		if op.placed != "" {
			name, op.placed, placed = op.placed, "", true
		} else if res == filesReplace {
			placed, err = filesReplaceExisting(ctx, op, item, name, place)
		} else {
			err = place(name)
			placed = err == nil
		}
		if placed && op.kind == filesOpMove && !op.sameFS() {
			if removeErr := filesRemoveMoved(ctx, op, item, op.dst.Join(op.dstDir, name)); removeErr != nil {
				op.placed = name
				var leftover *filesLeftoverError
				if errors.As(err, &leftover) {
					removeErr = &filesLeftoverError{removeErr, leftover.note}
				}
				return focus, i, fmt.Errorf("%s: %w", item.name, removeErr)
			}
		}
		if placed {
			focus = name
		}
		if err != nil {
			failed := i
			if placed {
				failed++ // only the replaced original is left to delete
			}
			return focus, failed, fmt.Errorf("%s: %w", item.name, err)
		}
	}
	return focus, -1, nil
}

// moveInPlace reports a move that renames within one side.
func (op *filesOp) moveInPlace() bool { return op.sameFS() && op.kind == filesOpMove }

// filesLeftoverError is a failed replace that left a file behind; note tells
// the user where.
type filesLeftoverError struct {
	err  error
	note string
}

func (e *filesLeftoverError) Error() string { return e.err.Error() + "; " + e.note }
func (e *filesLeftoverError) Unwrap() error { return e.err }

// filesReplaceExisting puts item in place of what's at name. The new copy
// arrives under a temporary name beside it and is swapped in only once it is
// complete, so a failure or a cancel leaves the original where it was.
// placed reports that the swap happened, even if err is set because the
// original couldn't be deleted afterwards.
//
// Across sides, a destination that can't rename or delete gets the transfer
// written over it instead (files overwritten, folders merged).
func filesReplaceExisting(ctx context.Context, op *filesOp, item filesItem, name string, place func(string) error) (placed bool, err error) {
	dst := op.dst
	if caps := dst.Caps(); !caps.Modify {
		if op.sameFS() {
			return false, fmt.Errorf("replace: %w (%s)", files.ErrUnsupported, caps.Reason)
		}
		err := place(name)
		return err == nil, err
	}
	temp := fmt.Sprintf(".whatthedock-%x", time.Now().UnixNano())
	target := dst.Join(op.dstDir, name)
	staged, old := dst.Join(op.dstDir, temp+".new"), dst.Join(op.dstDir, temp+".old")

	err = place(temp + ".new")
	if err == nil {
		err = ctx.Err()
	}
	// The swap and any undoing finish even when the operation is cancelled.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), filesSwapTimeout)
	defer cancel()
	if err != nil {
		return false, filesDropStaged(ctx, op, item, staged, err)
	}
	err = dst.Rename(ctx, target, old)
	hadOld := err == nil
	if files.IsNotExist(err) {
		err = nil // deleted meanwhile: nothing to keep
	}
	// A bind mount can show one folder on both sides. If moving the original
	// aside took the source with it, they are the same file.
	if hadOld && !op.moveInPlace() && !files.Exists(ctx, op.src, item.src) {
		err = errors.New("the source and the destination are the same file, or one holds the other")
	}
	if err == nil {
		if err = dst.Rename(ctx, staged, target); err != nil {
			err = filesUndoRename(ctx, dst, staged, target, err)
		}
	}
	if err != nil {
		err = filesUndoRename(ctx, dst, target, old, err)
		return false, filesDropStaged(ctx, op, item, staged, err)
	}
	if hadOld {
		if err := dst.Remove(ctx, old); err != nil && !files.IsNotExist(err) {
			op.trash = append(op.trash, old)
			return true, &filesLeftoverError{err, "replaced, but the old copy is still at " + old}
		}
	}
	return true, nil
}

// filesRemoveMoved deletes item's source once its copy is at target on the
// other side. A bind mount can put target inside the source, where deleting
// one deletes both, so the source is first renamed aside: if the copy goes
// with it, the source is put back. After any failure the source is at its own
// name again, so a retry as root can start over.
func filesRemoveMoved(ctx context.Context, op *filesOp, item filesItem, target string) error {
	const kept = "the copy is complete, but the source was not removed"
	if err := ctx.Err(); err != nil {
		return &filesLeftoverError{err, kept}
	}
	aside := op.src.Join(op.src.Parent(item.src), fmt.Sprintf(".whatthedock-%x.moved", time.Now().UnixNano()))
	undo := func(cause error) error {
		undoCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), filesSwapTimeout)
		defer cancel()
		return filesUndoRename(undoCtx, op.src, item.src, aside, cause)
	}
	swapCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), filesSwapTimeout)
	defer cancel()
	if err := op.src.Rename(swapCtx, item.src, aside); err != nil {
		return &filesLeftoverError{undo(err), kept}
	}
	// Not files.Exists: a check that fails must not count as a safe copy.
	if _, err := op.dst.Stat(swapCtx, target); files.IsNotExist(err) {
		return undo(errors.New("can't move a folder into itself: both sides show the same folder; the source was kept, with a copy inside it"))
	} else if err != nil {
		return &filesLeftoverError{undo(err), "couldn't check the copy, so the source was not removed"}
	}
	if err := op.src.Remove(ctx, aside); err != nil && !files.IsNotExist(err) {
		return &filesLeftoverError{undo(err), "the copy is complete, but the source was not fully removed"}
	}
	return nil
}

// filesDropStaged clears the temporary copy after a failed replace: a
// renamed source goes back where it was, a copy is deleted.
func filesDropStaged(ctx context.Context, op *filesOp, item filesItem, staged string, cause error) error {
	if op.moveInPlace() {
		return filesUndoRename(ctx, op.src, item.src, staged, cause)
	}
	if err := op.dst.Remove(ctx, staged); err != nil && !files.IsNotExist(err) {
		op.trash = append(op.trash, staged)
		return &filesLeftoverError{cause, "an unfinished copy is still at " + staged}
	}
	return cause
}

// filesUndoRename makes sure from is back after from → to failed or has to be
// reverted. When both exist the rename stopped partway through a copy across
// devices, and which one is complete isn't known: both are kept, and the
// error says where without offering a retry.
func filesUndoRename(ctx context.Context, f files.FS, from, to string, cause error) error {
	if !files.Exists(ctx, f, to) {
		return cause
	}
	if !files.Exists(ctx, f, from) && f.Rename(ctx, to, from) == nil {
		return cause
	}
	return &filesLeftoverError{errors.New(friendlyFilesError(cause)), "check " + to + " for the contents of " + from}
}

func (m Model) applyFilesOpDone(msg filesOpDoneMsg) (Model, tea.Cmd) {
	m.filesUI.busy, m.filesUI.cancel = false, nil
	if msg.err != nil {
		m.status, m.statusErr = msg.label+": "+friendlyFilesError(msg.err), true
		if msg.retry != nil || msg.retryOp != nil {
			m.filesUI.retry = &filesRetry{label: msg.label, err: friendlyFilesError(msg.err), simple: msg.retry, op: msg.retryOp, from: msg.retryFrom}
		}
	} else {
		m.status, m.statusErr = msg.label+" done", false
	}
	var cmds []tea.Cmd
	for pane, reload := range msg.reload {
		if !reload {
			continue
		}
		if msg.focus != "" && pane == m.filesUI.active {
			m.filesUI.panes[pane].loading = true
			cmds = append(cmds, m.filesListCmd(pane, m.filesUI.panes[pane].dir, msg.focus))
			continue
		}
		cmds = append(cmds, m.filesReload(pane))
	}
	// Selections are spent once acted on.
	for pane := range m.filesUI.panes {
		if msg.reload[pane] {
			m.filesUI.panes[pane].selected = nil
		}
	}
	return m, tea.Batch(cmds...)
}

// filesCopyToOther copies (or moves) the active pane's targets into the
// other pane's folder.
func (m Model) filesCopyToOther(kind filesOpKind) (Model, tea.Cmd) {
	from, to := m.filesUI.active, 1-m.filesUI.active
	op := &filesOp{
		kind: kind, src: m.filesUI.panes[from].fs, dst: m.filesUI.panes[to].fs,
		dstDir: m.filesUI.panes[to].dir, items: m.filesUI.targets(from),
	}
	return m.filesStartOp(op)
}

func (m *Model) filesYank(cut bool) {
	pane := m.filesUI.active
	items := m.filesUI.targets(pane)
	if len(items) == 0 {
		return
	}
	m.filesUI.clip = &filesClip{fs: m.filesUI.panes[pane].fs, pane: pane, items: items, cut: cut}
	verb := "copied"
	if cut {
		verb = "cut"
	}
	m.status, m.statusErr = filesItemsLabel(items)+" "+verb+" · p pastes into the current folder", false
	m.filesUI.panes[pane].selected = nil
}

func (m Model) filesPaste() (Model, tea.Cmd) {
	clip := m.filesUI.clip
	if clip == nil {
		m.status, m.statusErr = "nothing to paste · y copies, x cuts", false
		return m, nil
	}
	kind := filesOpCopy
	if clip.cut {
		kind = filesOpMove
	}
	pane := m.filesUI.panes[m.filesUI.active]
	op := &filesOp{kind: kind, src: clip.fs, dst: pane.fs, dstDir: pane.dir, items: clip.items}
	return m.filesStartOp(op)
}

// --- View and edit -----------------------------------------------------------

func (m *Model) filesPreviewCmd(pane int, entry files.Entry) tea.Cmd {
	p := m.filesUI.panes[pane]
	m.filesUI.previewID++
	f, path, epoch, id := p.fs, p.fs.Join(p.dir, entry.Name), m.filesUI.epoch, m.filesUI.previewID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), filesListTimeout)
		defer cancel()
		data, err := f.ReadFile(ctx, path, filesPreviewMax)
		return filesPreviewMsg{epoch: epoch, id: id, title: entry.Name, data: data, err: err}
	}
}
