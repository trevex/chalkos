// Command agent is chalktest-agent, the service of the test images' chalktest flavor, as a
// flavor's own agent is one: a notify unit granted the node's certificate, which it serves node
// peers of its cluster with on port 50100 and dials them with through pkg/nodetrust, and the
// Manifest documents, which it reads as credentials. Its socket answers the fixture's thin hooks:
// its status, with the reloads it counted and the output chalktest-facts, and a dial of another
// node's agent. It keeps a self-signed certificate of its own, which the image declares in
// chalkos.certificates.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/nodetrust"
	"github.com/chalkos-dev/chalkos/test/fixtures/agent/sock"
)

type agent struct {
	credentials string
	facts       string
	reloads     atomic.Int64
	node        string
}

func main() {
	socket := flag.String("socket", sock.Path, "the socket the hooks ask")
	certificate := flag.String("certificate", "/var/lib/chalktest/agent.crt", "the agent's own certificate, written once")
	facts := flag.String("facts", "", "the file of the output chalktest-facts")
	flag.Parse()
	log.SetFlags(0)
	a := &agent{credentials: os.Getenv("CREDENTIALS_DIRECTORY"), facts: *facts}
	if err := run(a, *socket, *certificate); err != nil {
		log.Fatal(err)
	}
}

func run(a *agent, socket, certificate string) error {
	if err := selfSigned(certificate); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			log.Printf("reloaded, %d times", a.reloads.Add(1))
		}
	}()

	// Before the install the node holds no certificate, and the agent serves no peer.
	if cert, err := nodetrust.Credential(a.credentials); err != nil {
		log.Printf("serving no node peers: %v", err)
	} else {
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return err
		}
		a.node = leaf.Subject.CommonName
		peers, err := tls.Listen("tcp", ":"+sock.Port, nodetrust.ServerConfig(nodetrust.Dir, a.credentials))
		if err != nil {
			return err
		}
		defer peers.Close()
		go a.servePeers(peers)
	}

	ln, err := listenUnix(socket)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	if err := notify("READY=1"); err != nil {
		return err
	}
	log.Printf("serving as %q", a.node)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func() {
			if err := sock.Serve(conn, a.handle); err != nil {
				log.Printf("answer a hook: %v", err)
			}
		}()
	}
}

// listenUnix listens at path, in place of the socket an earlier run left.
func listenUnix(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return net.Listen("unix", path)
}

// servePeers answers each node peer that passed the handshake with the node's name.
func (a *agent) servePeers(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			t := conn.(*tls.Conn)
			if err := t.Handshake(); err != nil {
				log.Printf("refused a peer from %s: %v", conn.RemoteAddr(), err)
				return
			}
			log.Printf("answered %s", t.ConnectionState().PeerCertificates[0].Subject.CommonName)
			fmt.Fprintln(conn, a.node)
		}()
	}
}

func (a *agent) handle(req sock.Request) (any, error) {
	switch req.Op {
	case sock.OpStatus:
		return a.status()
	case sock.OpDial:
		return a.dial(req.Address)
	}
	return nil, fmt.Errorf("unknown operation %q", req.Op)
}

func (a *agent) status() (sock.Status, error) {
	s := sock.Status{Node: a.node, Reloads: int(a.reloads.Load()), Manifests: []string{}}
	entries, err := os.ReadDir(a.credentials)
	if err != nil && a.credentials != "" {
		return s, err
	}
	for _, e := range entries {
		if name, ok := strings.CutPrefix(e.Name(), "document_Manifest."); ok {
			s.Manifests = append(s.Manifests, strings.TrimSuffix(name, ".json"))
		}
	}
	slices.Sort(s.Manifests)
	if a.facts != "" {
		data, err := os.ReadFile(a.facts)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return s, err
		}
		if len(data) > 0 {
			if err := json.Unmarshal(data, &s.Facts); err != nil {
				return s, fmt.Errorf("%s: %w", a.facts, err)
			}
		}
	}
	return s, nil
}

// dial reaches the agent at address as the node, and reads the peer's name.
func (a *agent) dial(address string) (sock.Dial, error) {
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: nodetrust.ClientConfig(nodetrust.Dir, a.credentials)}
	conn, err := d.Dial("tcp", address)
	if err != nil {
		return sock.Dial{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil {
		return sock.Dial{}, fmt.Errorf("read the peer's name: %w", err)
	}
	return sock.Dial{Peer: strings.TrimSpace(string(buf[:n]))}, nil
}

// selfSigned writes a self-signed certificate of a year to path unless it exists.
func selfSigned(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		Subject:      pkix.Name{CommonName: "chalktest agent"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.AddDate(1, 0, 0),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

// notify sends state to systemd, as sd_notify does.
func notify(state string) error {
	socket := os.Getenv("NOTIFY_SOCKET")
	if socket == "" {
		return nil
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write([]byte(state))
	return err
}
