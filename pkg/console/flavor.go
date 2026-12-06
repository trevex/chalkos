package console

import (
	"bytes"
	"context"
	"io"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
)

// flavorEvery is the time between two reads of the flavor's tab while it is on screen; each read
// runs the flavor's status hooks, each in a unit of its own.
const flavorEvery = 5 * time.Second

// flavor is the tab of the image's flavor: the blocks its status hooks answer, status.admin's
// after status.hook's, as chalkctl status prints them, with each problem in the warning colour.
// The console runs as root, so it calls status.admin too.
type flavor struct {
	c    Client
	info *nodev1.InfoResponse
	// hooks are the status hooks of the image whose root hash is of, read from its contract once
	// per image.
	hooks  display.Hooks
	of     []byte
	blocks Source[[]display.Block]
	// reading is set while a read runs; read is when the last one ended.
	reading bool
	read    time.Time
	pane    Pane
}

func newFlavor() *flavor { return &flavor{} }

func (f *flavor) Title() string { return f.info.GetFlavor() }

// Applies tells that the tab shows for an installed node of an image with a flavor.
func (f *flavor) Applies(info *nodev1.InfoResponse) bool {
	return info.GetFlavor() != "" && (NodeMsg{Info: Source[*nodev1.InfoResponse]{Value: info}}).Normal()
}

func (f *flavor) Init(c Client) tea.Cmd { f.c = c; return nil }

// flavorMsg is what one read of the flavor's tab gave: the status hooks of the image of, when the
// read took them from its contract, and their blocks.
type flavorMsg struct {
	of     []byte
	hooks  display.Hooks
	blocks []display.Block
	err    error
	at     time.Time
}

func (f *flavor) Update(msg tea.Msg) (Tab, tea.Cmd) {
	switch msg := msg.(type) {
	case NodeMsg:
		if msg.Info.Value != nil {
			f.info = msg.Info.Value
		}
	case TickMsg:
		if msg.Shown && !msg.Idle && !f.reading && msg.Now.Sub(f.read) >= flavorEvery {
			f.reading = true
			return f, f.readAll(msg.Now)
		}
	case flavorMsg:
		if msg.of != nil {
			f.of, f.hooks = msg.of, msg.hooks
		}
		f.blocks.Set(msg.blocks, msg.err, msg.at)
		f.reading, f.read = false, msg.at
	case tea.KeyPressMsg:
		f.pane.Key(msg)
	}
	return f, nil
}

// readAll reads the status hooks from the image's contract, unless it read them of the image the
// node runs already, and runs them.
func (f *flavor) readAll(now time.Time) tea.Cmd {
	c, root := f.c, f.info.GetRootHash()
	hooks, known := f.hooks, len(f.of) > 0 && bytes.Equal(f.of, root)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		r := flavorMsg{at: now}
		if !known {
			contract, err := c.Contract(ctx)
			if err == nil {
				hooks, err = display.HooksOf(contract.GetOrchestration())
			}
			if err != nil {
				r.err = err
				return r
			}
			r.of, r.hooks = root, hooks
		}
		r.blocks = []display.Block{}
		for _, name := range []string{hooks.Hook, hooks.Admin} {
			if name == "" {
				continue
			}
			facts, err := c.Hook(ctx, name)
			var s display.Status
			if err == nil {
				s, err = display.Decode(facts)
			}
			if err != nil {
				r.err = err
				return r
			}
			r.blocks = append(r.blocks, s.Blocks...)
		}
		return r
	}
}

func (f *flavor) View(width, height int) string {
	name := OneLine(f.info.GetFlavor())
	if f.read.IsZero() {
		return "Reading the status of the " + name + " flavor..."
	}
	var b strings.Builder
	if p := f.blocks.Problem("status hooks"); p != "" {
		b.WriteString(ErrorStyle.Render(p) + "\n")
	}
	if len(f.of) > 0 && f.hooks.Hook == "" {
		b.WriteString("The " + name + " flavor reports no status: its image names no status hook.\n")
	}
	for _, block := range f.blocks.Value {
		text := Section(func(w io.Writer) error { return statusview.WriteBlocks(w, []display.Block{block}) })
		if !block.Problem {
			b.WriteString(text)
			continue
		}
		for _, line := range strings.SplitAfter(strings.TrimSuffix(text, "\n"), "\n") {
			b.WriteString(WarnStyle.Render(strings.TrimSuffix(line, "\n")) + "\n")
		}
	}
	return f.pane.View(b.String(), width, height)
}
