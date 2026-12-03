// Package kubernetes is the console's Kubernetes tab: the flavor's section of the node's status,
// with the Node's Ready condition and the pods that do not run, and the warning before a reboot,
// a shutdown or a rollback of the image, which skip chalkctl's drain.
package kubernetes

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/console"
	"github.com/trevex/chalkos/pkg/flavor"
	kubernetesview "github.com/trevex/chalkos/pkg/statusview/flavors/kubernetes"
)

// StatusClient reads the Kubernetes flavor's status and its speaker's BGP, as the generated client
// of KubernetesService does.
type StatusClient interface {
	Status(context.Context, *kubernetesv1.StatusRequest) (*kubernetesv1.StatusResponse, error)
	BGPStatus(context.Context, *kubernetesv1.BGPStatusRequest) (*kubernetesv1.BGPStatusResponse, error)
}

// Tab is the Kubernetes tab.
type Tab struct {
	client StatusClient
	status console.Source[*kubernetesv1.StatusResponse]
	// normal is set while the node is installed and its image has the flavor, as the flavor
	// answers in normal mode alone.
	normal  bool
	reading bool
	// read is when the last read started.
	read time.Time
	pane console.Pane
}

// The tab reads the status every shownEvery while on screen and every hiddenEvery while not,
// which keeps the warning before a reboot current; while the console is idle it reads none. Each
// read asks the API server for the Node and the node's pods.
const (
	shownEvery  = 5 * time.Second
	hiddenEvery = 30 * time.Second
)

// readTimeout bounds a read; the flavor bounds its own reads of the API server.
const readTimeout = 20 * time.Second

var (
	_ console.Tab            = (*Tab)(nil)
	_ console.PowerWarner    = (*Tab)(nil)
	_ console.NetworkSection = (*Tab)(nil)
)

// New returns the tab, which reads the flavor's status through client.
func New(client StatusClient) *Tab { return &Tab{client: client} }

func (t *Tab) Title() string { return "Kubernetes" }

// NetworkBGP reads the Kubernetes flavor's speaker. The router shows its sessions in its own tab.
func (t *Tab) NetworkBGP(ctx context.Context) (*nodev1.BGPStatus, error) {
	resp, err := t.client.BGPStatus(ctx, &kubernetesv1.BGPStatusRequest{})
	if err != nil {
		return nil, err
	}
	return resp.Bgp, nil
}

func (t *Tab) Applies(info *nodev1.InfoResponse) bool {
	return info.GetFlavor() == flavor.Kubernetes
}

func (t *Tab) Init(console.Client) tea.Cmd { return nil }

// statusMsg is a read of the flavor's status.
type statusMsg struct {
	status *kubernetesv1.StatusResponse
	err    error
	at     time.Time
}

func (t *Tab) Update(msg tea.Msg) (console.Tab, tea.Cmd) {
	switch msg := msg.(type) {
	case console.NodeMsg:
		t.normal = msg.Normal() && t.Applies(msg.Info.Value)
		// The first read follows the node's, so that the warning holds before the tab is shown.
		if t.read.IsZero() {
			return t, t.readAt(msg.Info.At)
		}
	case console.TickMsg:
		every := hiddenEvery
		if msg.Shown {
			every = shownEvery
		}
		if !msg.Idle && msg.Now.Sub(t.read) >= every {
			return t, t.readAt(msg.Now)
		}
	case statusMsg:
		t.reading = false
		t.status.Set(msg.status, msg.err, msg.at)
	case tea.KeyPressMsg:
		t.pane.Key(msg)
	}
	return t, nil
}

// readAt reads the status at now, unless the node is not installed or a read runs.
func (t *Tab) readAt(now time.Time) tea.Cmd {
	if !t.normal || t.reading {
		return nil
	}
	t.reading, t.read = true, now
	client := t.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		resp, err := client.Status(ctx, &kubernetesv1.StatusRequest{})
		if err != nil {
			return statusMsg{err: err, at: now}
		}
		return statusMsg{status: resp, at: now}
	}
}

func (t *Tab) View(width, height int) string {
	var b strings.Builder
	// line writes a line of text wrapped to width, each row passed through style.
	line := func(text string, style func(string) string) {
		for row := range strings.SplitSeq(console.Wrap(text, width), "\n") {
			b.WriteString(style(row) + "\n")
		}
	}
	plain := func(s string) string { return s }
	errorStyle := func(s string) string { return console.ErrorStyle.Render(s) }
	switch {
	case !t.normal:
		line("Kubernetes runs once the node is installed.", plain)
	case t.status.Value == nil && t.status.Err == nil:
		line("Reading the Kubernetes status...", plain)
	}
	if p := t.status.Problem("kubernetes status"); p != "" {
		line(p, errorStyle)
	}
	k := t.status.Value
	if k == nil {
		return t.pane.View(b.String(), width, height)
	}
	for _, l := range kubernetesview.StatusLines(k) {
		line(console.OneLine(l), plain)
	}
	b.WriteString(console.Section(func(w io.Writer) error { return kubernetesview.WriteRevoked(w, k) }))
	switch {
	case k.PodsError != "":
		line(console.OneLine("pods unknown: "+k.PodsError), errorStyle)
	case len(k.PodsNotRunning) > 0:
		b.WriteString("pods not running:\n")
		for _, p := range k.PodsNotRunning {
			line(console.OneLine(strings.TrimRight(fmt.Sprintf("  %s/%s: %s %s", p.Namespace, p.Name, p.Phase, p.Reason), " ")), plain)
		}
		if n := kubernetesview.MorePods(k); n > 0 {
			line(fmt.Sprintf("  and %d more", n), plain)
		}
	}
	return t.pane.View(b.String(), width, height)
}

// PowerWarning warns that the console reboots, shuts down and rolls back the image without
// chalkctl's drain, and on a control plane without its etcd quorum check too. A node whose kind
// is unknown, as the flavor's status could not be read yet, may be a control plane.
func (t *Tab) PowerWarning() string {
	const (
		worker       = "chalkctl node reboot and upgrade --rollback drain the node first; the console does not."
		controlPlane = "chalkctl node reboot and upgrade --rollback drain the node and check etcd's quorum first; the console does neither."
	)
	kind := t.status.Value.GetKind()
	switch {
	case !t.normal:
		return ""
	case kind == "":
		return "The node may be a control plane: " + controlPlane
	case kind == "controlplane":
		return controlPlane
	}
	return worker
}
