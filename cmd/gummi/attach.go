package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/notify"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/webclient"
)

// tryAttachWeb checks whether a local `gummi web` server is running for this
// workspace (via server.json) and, if so, attaches the TUI to it. It returns
// ok=false when no local server.json exists so the caller falls back to the
// usual InstanceHeldError message.
func tryAttachWeb(held *state.InstanceHeldError) (err error, ok bool) {
	cwd, err := os.Getwd()
	if err != nil {
		return err, true
	}
	ws, err := state.Open(resolveRoot(cwd))
	if err != nil {
		return nil, false
	}
	ref, err := readServerFile(ws)
	if err != nil {
		return nil, false
	}
	target := attachTarget(ref.Addr)
	client, err := webclient.New(webclient.Config{Addr: target, TLS: ref.TLS})
	if err != nil {
		return fmt.Errorf("connecting to gummi web: %w", err), true
	}
	tokens, _ := webclient.DefaultTokenStore()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	if err := ensureAttachedAuth(ctx, client, tokens, ws.Root, os.Stdin, os.Stderr); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, true
		}
		if held != nil && errors.Is(err, errServerUnreachable) {
			return held, true
		}
		return err, true
	}

	shell := buildAttachedShell(client, ws)
	defer shell.CloseRemote()
	if f, ferr := client.Form(ctx); ferr == nil {
		shell.SetEnvelope(f.Envelope)
	}
	shell.OpenNewSession()
	p := tea.NewProgram(shell)
	defer quitOnHangup(p)()
	_, runErr := p.Run()
	clearScreenOnExit(os.Stdout)
	return runErr, true
}

func buildAttachedShell(client *webclient.Client, ws state.Workspace) *ui.Shell {
	th, _ := theme.ByName(cmp.Or(os.Getenv("GUMMI_THEME"), "dark"))
	shell := ui.NewShell(th, version())
	shell.AttachRemote(client, ws, client.BaseURL())
	notifyMode := notify.Bell
	if v := os.Getenv("GUMMI_NOTIFY"); v != "" {
		notifyMode = notify.ParseMode(v)
	}
	shell.SetNotifier(notify.New(notifyMode, os.Stderr))
	if strings.EqualFold(os.Getenv("GUMMI_COPILOT_HINT"), "off") {
		shell.SetCopilotHint(false)
	}
	if strings.EqualFold(os.Getenv("GUMMI_MOTION"), "off") {
		shell.SetMotion(false)
	}
	configureTerminalModes(shell)
	return shell
}

// attachTarget turns server.json's bind address into a dialable address for
// the local TUI: 0.0.0.0:port becomes 127.0.0.1:port, loopback stays as-is,
// and an explicit interface IP is dialed directly.
func attachTarget(addr string) string {
	if target, err := adminTarget(addr); err == nil {
		return target
	}
	return addr
}

var errServerUnreachable = errors.New("gummi web server is unreachable")

// ensureAttachedAuth verifies the client is authorized to talk to the running
// `gummi web` host, pairing once and remembering the device token in tokens
// when pairing is enabled.
func ensureAttachedAuth(ctx context.Context, client *webclient.Client, tokens *webclient.TokenStore, wsRoot string, in io.Reader, out io.Writer) error {
	if tok := tokens.Get(wsRoot, client.HostOrigin()); tok != "" {
		client.SetToken(tok)
	}
	id, err := client.Identity(ctx)
	if err != nil {
		return fmt.Errorf("%w (%s): %w", errServerUnreachable, client.BaseURL(), err)
	}
	if id.Authed {
		return nil
	}
	if id.Approval == webapi.ApprovalPending {
		if err := waitForApproval(ctx, client, out); err == nil {
			return nil
		} else if errors.Is(err, context.Canceled) {
			return err
		} else {
			_, _ = fmt.Fprintf(out, "gummi: %v\n", err)
			_ = tokens.Delete(wsRoot, client.HostOrigin())
			client.SetToken("")
			// Refresh identity before re-pairing.
			if id, err = client.Identity(ctx); err != nil {
				return err
			}
		}
	} else if client.Token() != "" {
		// Saved token was revoked or rejected; clear it before pairing fresh.
		_ = tokens.Delete(wsRoot, client.HostOrigin())
		client.SetToken("")
	}

	if !id.PairingLive {
		_ = client.RequestPairing(ctx)
	}

	_, _ = fmt.Fprintf(out, "gummi: attaching to gummi web at %s\n", client.BaseURL())
	reader := bufio.NewReader(in)
	defaultName := defaultPersonName()

	for attempt := 0; attempt < 3; attempt++ {
		_, _ = fmt.Fprint(out, "Enter pairing code (from gummi web terminal, or run `gummi web pair`): ")
		code, rerr := readLineCtx(ctx, reader)
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return errors.New("pairing cancelled (no terminal input)")
			}
			return rerr
		}
		code = strings.TrimSpace(code)
		if code == "" {
			return errors.New("pairing cancelled")
		}

		name := defaultName
		if defaultName != "" {
			_, _ = fmt.Fprintf(out, "Your name [%s]: ", defaultName)
		} else {
			_, _ = fmt.Fprint(out, "Your name: ")
		}
		entered, rerr := readLineCtx(ctx, reader)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return rerr
		}
		if s := strings.TrimSpace(entered); s != "" {
			name = s
		}

		resp, tok, perr := client.Pair(ctx, code, name)
		if perr != nil {
			var apiErr *webclient.APIError
			if errors.As(perr, &apiErr) && apiErr.Body.Remaining != nil && *apiErr.Body.Remaining > 0 {
				_, _ = fmt.Fprintf(out, "gummi: %s (%d tries left)\n", apiErr.Error(), *apiErr.Body.Remaining)
				continue
			}
			return fmt.Errorf("pairing failed: %w", perr)
		}
		if tok != "" {
			if serr := tokens.Set(wsRoot, client.HostOrigin(), tok); serr != nil {
				_, _ = fmt.Fprintf(out, "gummi: warning: could not save pairing token: %v\n", serr)
			}
		}
		if resp.Pending {
			if err := waitForApproval(ctx, client, out); err != nil {
				if !errors.Is(err, context.Canceled) {
					_ = tokens.Delete(wsRoot, client.HostOrigin())
					client.SetToken("")
				}
				return err
			}
		}
		return nil
	}
	return errors.New("pairing failed after 3 attempts")
}

// waitForApproval listens on the server's waiting SSE stream until a paired
// device approves or rejects this TUI pairing request.
func waitForApproval(ctx context.Context, client *webclient.Client, out io.Writer) error {
	_, _ = fmt.Fprintln(out, "gummi: waiting for approval on a paired device… (Ctrl-C to cancel)")
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		stream, err := client.Stream(ctx, "")
		if err != nil {
			// Fall back to a brief poll if the stream cannot open yet.
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
			id, ierr := client.Identity(ctx)
			if ierr == nil {
				if done, derr := checkApprovalState(id); done {
					return derr
				}
			}
			continue
		}
		stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
		for {
			ev, nerr := stream.Next()
			if nerr != nil {
				stop()
				_ = stream.Close()
				break
			}
			if ev.Change != nil && ev.Change.Kind == webapi.ChangePairing {
				id, ierr := client.Identity(ctx)
				if ierr == nil {
					if done, derr := checkApprovalState(id); done {
						stop()
						_ = stream.Close()
						return derr
					}
				}
			}
		}
		// Re-check identity after stream closes (e.g. server closed stream on approval/rejection).
		if ctx.Err() != nil {
			return ctx.Err()
		}
		id, ierr := client.Identity(ctx)
		if ierr == nil {
			if done, derr := checkApprovalState(id); done {
				return derr
			}
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func checkApprovalState(id webapi.Identity) (done bool, err error) {
	if id.Authed {
		return true, nil
	}
	switch id.Approval {
	case webapi.ApprovalPending:
		return false, nil
	case webapi.ApprovalRejected:
		return true, errors.New("pairing request was turned away on a paired device")
	case webapi.ApprovalExpired:
		return true, errors.New("pairing request expired before anyone approved it")
	default:
		return true, errors.New("pairing request was withdrawn")
	}
}

func readLineCtx(ctx context.Context, r *bufio.Reader) (string, error) {
	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- res{line, err}
	}()
	select {
	case out := <-ch:
		return out.line, out.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func defaultPersonName() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(u.Name)
	if name == "" {
		name = strings.TrimSpace(u.Username)
	}
	// Strip macOS/Unix GECOS comma fields if any.
	if head, _, ok := strings.Cut(name, ","); ok {
		name = strings.TrimSpace(head)
	}
	// Avoid reserved actor names ("user", "local", "autopilot", "goal").
	switch strings.ToLower(name) {
	case "", "user", "local", "autopilot", "goal":
		return ""
	}
	return name
}
