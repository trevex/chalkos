package chalkd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/anypb"

	checkv1 "github.com/trevex/chalkos/pkg/api/check/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/check"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/imagecheck"
	"github.com/trevex/chalkos/pkg/outputs"
)

// Check is chalkd check: the image checks config for itself before it boots, as a running chalkd
// asks it to. It reads a chalkos.check.v1 Input on stdin, writes the Result to stdout, both as
// protobuf JSON, and asks for facts on the Unix socket at socket. It checks with what the etc of
// system, the image's NixOS system, holds, never the running image's /etc. Validators, renderers
// and checks run as its children in its sandbox, with their files below dir, which it removes
// after. A refusal and a fault of the image are part of the result; Check's own error is one of
// its input or output.
func (s *Server) Check(ctx context.Context, system, socket, dir string, stdin io.Reader, stdout io.Writer) error {
	data, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("read the input: %w", err)
	}
	in := &checkv1.Input{}
	if err := protojson.Unmarshal(data, in); err != nil {
		return fmt.Errorf("the input: %w", err)
	}
	res := s.checkInput(ctx, system, dir, in, imagecheck.DialFacts(ctx, socket))
	out, err := protojson.Marshal(res)
	if err != nil {
		return err
	}
	_, err = stdout.Write(out)
	return err
}

// checkInput checks in with what the image at system holds.
func (s *Server) checkInput(ctx context.Context, system, dir string, in *checkv1.Input, f *imagecheck.RemoteFacts) *checkv1.Result {
	img, err := s.systemImage(system, in.GetPlatform(), dir)
	if err != nil {
		return &checkv1.Result{Error: err.Error()}
	}
	delivered, err := imagecheck.DecodeRedacted(in.GetDelivered())
	if err != nil {
		return &checkv1.Result{Error: fmt.Sprintf("the delivered documents: %v", err)}
	}
	old, err := imagecheck.DecodeRedacted(in.GetOld())
	if err != nil {
		return &checkv1.Result{Error: fmt.Sprintf("the old documents: %v", err)}
	}
	res, err := check.Run(ctx, img, check.Input{Node: in.GetNode(), Delivered: delivered, Old: old, Facts: f.For})
	refusal, refused := errors.AsType[*check.Refusal](err)
	switch {
	case refused:
		rr, _ := refusal.ReasonDetail()
		r := &checkv1.Refusal{Stage: string(refusal.Stage), Message: refusal.Message, Reason: rr.Name, Domain: rr.Domain}
		for _, f := range refusal.Failures {
			r.Failures = append(r.Failures, f.String())
		}
		return &checkv1.Result{Refusal: r, Identity: string(res.Identity)}
	case err != nil:
		return &checkv1.Result{Error: err.Error()}
	}
	// The image renders its outputs again at its boot.
	if res.Staged != nil {
		res.Staged.Discard()
	}
	docs, err := imagecheck.Encode(res.Documents)
	if err != nil {
		return &checkv1.Result{Error: err.Error()}
	}
	return &checkv1.Result{Documents: docs, Identity: string(res.Identity), Warnings: res.Warnings}
}

// systemImage is what the image whose NixOS system is system checks config with, read from its
// etc: its schemas and their rules, its validators and outputs, run and rendered below dir, and
// the target its flavor's facts give, on platform. It plans no effects: an image that does not
// run has none to take.
func (s *Server) systemImage(system, platform, dir string) (check.Image, error) {
	c, err := contract.Load(filepath.Join(system, contract.DefaultDir))
	if err != nil {
		return check.Image{}, err
	}
	facts, err := imageFacts(s.Plugins.All(), func(h flavor.NodeFacts) (*anypb.Any, error) {
		return h.SystemFacts(func(path string) ([]byte, error) { return os.ReadFile(filepath.Join(system, path)) })
	})
	if err != nil {
		return check.Image{}, err
	}
	t := config.Target{Platform: platform}
	if err := s.target(facts, &t); err != nil {
		return check.Image{}, err
	}
	img, err := imageOf(c, outputs.Renderer{Root: dir, Run: outputs.Direct{}, KeepOwner: true})
	if err != nil {
		return check.Image{}, fmt.Errorf("the image's rules: %w", err)
	}
	img.Target = t
	return img, nil
}
