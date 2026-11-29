package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestAppControlSocketExplicitTakeoverAndHolderWarning(t *testing.T) {
	prevInterval := controlStandbyPollInterval
	controlStandbyPollInterval = 25 * time.Millisecond
	t.Cleanup(func() { controlStandbyPollInterval = prevInterval })

	dir, err := os.MkdirTemp("/tmp", "sh-app-m1-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "control.sock")

	pump := func(ctx context.Context, a *App) {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-a.postWake:
					for {
						fn, ok := a.popAction()
						if !ok {
							break
						}
						fn()
					}
				}
			}
		}()
	}

	newTestApp := func(version string, takeover bool) *App {
		scr := tcell.NewSimulationScreen("UTF-8")
		if err := scr.Init(); err != nil {
			t.Fatalf("init sim screen: %v", err)
		}
		t.Cleanup(scr.Fini)
		return New(scr, nil, Options{
			Version:       version,
			Session:       "m1",
			ControlSocket: sock,
			Takeover:      takeover,
			ConfigPath:    filepath.Join(dir, "missing.toml"),
		})
	}

	// 1. Primary (0.1.9) owns control socket.
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	app1 := newTestApp("0.1.9", false)
	pump(ctx1, app1)
	app1.startControlServer(ctx1)
	defer app1.shutdown()

	// 2. Standby instance (0.1.10, Takeover=false) probes holder and shows warning toast with PID & version!
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	app2 := newTestApp("0.1.10", false)
	pump(ctx2, app2)
	app2.startControlServer(ctx2)
	defer app2.shutdown()

	wantPID := fmt.Sprintf("pid %d", os.Getpid())
	deadline := time.Now().Add(2 * time.Second)
	var toastText string
	for time.Now().Before(deadline) {
		ch := make(chan string, 1)
		app2.post(func() {
			if app2.state.Toast != nil {
				ch <- app2.state.Toast.Message
			} else {
				ch <- ""
			}
		})
		if txt := <-ch; txt != "" {
			toastText = txt
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(toastText, wantPID) || !strings.Contains(toastText, "0.1.9") || !strings.Contains(toastText, "--takeover") {
		t.Fatalf("expected standby holder warning with PID, 0.1.9, and --takeover, got %q", toastText)
	}

	// 3. Third instance with Takeover=true asks app1 to release and immediately takes ownership!
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	app3 := newTestApp("0.1.10", true)
	pump(ctx3, app3)
	app3.startControlServer(ctx3)
	defer app3.shutdown()

	if got := app3.ControlSocketPath(); got != sock {
		t.Fatalf("takeover instance ControlSocketPath = %q, want %q", got, sock)
	}
	if got := app1.ControlSocketPath(); got != "" {
		t.Fatalf("previous holder should have released control socket, got %q", got)
	}

	// 4. `status` on sock now reports Version="0.1.10" from app3!
	rep, err := control.Send(ctx3, sock, control.Request{Op: "status"})
	if err != nil || !rep.OK {
		t.Fatalf("status after takeover failed: rep=%+v err=%v", rep, err)
	}
	var snap control.StatusSnapshot
	if err := json.Unmarshal(rep.Data, &snap); err != nil {
		t.Fatalf("unmarshal StatusSnapshot: %v", err)
	}
	if snap.Version != "0.1.10" || snap.StartedAt == 0 {
		t.Fatalf("expected status Version=0.1.10 and StartedAt>0, got %+v", snap)
	}
}
