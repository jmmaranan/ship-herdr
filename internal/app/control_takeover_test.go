package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/control"
)

func TestAppControlSocketStandbyTakeover(t *testing.T) {
	prevInterval := controlStandbyPollInterval
	controlStandbyPollInterval = 20 * time.Millisecond
	t.Cleanup(func() { controlStandbyPollInterval = prevInterval })

	dir, err := os.MkdirTemp("/tmp", "sh-app-takeover-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "control.sock")

	newTestApp := func(session string) *App {
		scr := tcell.NewSimulationScreen("UTF-8")
		if err := scr.Init(); err != nil {
			t.Fatalf("init sim screen: %v", err)
		}
		t.Cleanup(scr.Fini)
		return New(scr, nil, Options{
			Session:       session,
			ControlSocket: sock,
			ConfigPath:    filepath.Join(dir, "missing.toml"),
		})
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	app1 := newTestApp("primary")
	app1.startControlServer(ctx1)
	defer app1.shutdown()

	if got := app1.ControlSocketPath(); got != sock {
		t.Fatalf("primary ControlSocketPath = %q, want %q", got, sock)
	}

	// Secondary instance starts while primary owns the socket -> enters standby.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	app2 := newTestApp("secondary")
	app2.startControlServer(ctx2)
	defer app2.shutdown()

	if got := app2.ControlSocketPath(); got != "" {
		t.Fatalf("secondary should start in standby (empty path), got %q", got)
	}

	// Primary exits; secondary must automatically acquire ownership of sock.
	app1.shutdown()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if app2.ControlSocketPath() == sock {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := app2.ControlSocketPath(); got != sock {
		t.Fatalf("secondary failed to take over control socket %q, got %q", sock, got)
	}

	// Verify secondary actually serves requests on the taken-over socket.
	go func() {
		for {
			select {
			case <-ctx2.Done():
				return
			case <-app2.postWake:
				for {
					fn, ok := app2.popAction()
					if !ok {
						break
					}
					fn()
				}
			}
		}
	}()
	rep, err := control.Send(ctx2, sock, control.Request{Op: "ping"})
	if err != nil || !rep.OK {
		t.Fatalf("ping after takeover failed: rep=%+v err=%v", rep, err)
	}

	app2.shutdown()
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("expected control socket removed after secondary shutdown")
	}
}
