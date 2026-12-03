package trust

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCommandDriverMarksTheCommandAnInterruptCut(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	spec := DriverSpec{Name: "slow", Kind: DriverCommand, Run: []string{"sleep", "5"}}

	result := RunDriver(ctx, RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Spec: spec})

	if result.Passed || !result.Interrupted {
		t.Fatalf("result = %#v, want a failure marked interrupted", result)
	}
}

func TestCommandDriverTimeoutIsNotAnInterrupt(t *testing.T) {
	dir := t.TempDir()
	spec := DriverSpec{Name: "slow", Kind: DriverCommand, Run: []string{"sleep", "5"}, Timeout: "200ms"}

	result := RunDriver(context.Background(), RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Spec: spec})

	if result.Passed || result.Interrupted {
		t.Fatalf("result = %#v, want a timeout that is not an interrupt", result)
	}
}

func TestAndroidDriverKeepsAFlowFailureWhenAnInterruptComesDuringCleanup(t *testing.T) {
	root := androidProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := &fakeAndroid{devices: "emulator-5554\tdevice\n", maestroErr: errors.New("exit status 1"), onPull: cancel}
	useFakeAndroid(t, fake)

	result := RunDriver(ctx, RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: androidSpec()})

	if result.Passed || result.Interrupted {
		t.Fatalf("result = %#v, want the flow failure counted, not interrupted", result)
	}
}

func TestAndroidDriverMarksTheFlowAnInterruptCut(t *testing.T) {
	root := androidProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	fake := &fakeAndroid{devices: "emulator-5554\tdevice\n", blockMaestro: true}
	useFakeAndroid(t, fake)

	result := RunDriver(ctx, RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: androidSpec()})

	if result.Passed || !result.Interrupted {
		t.Fatalf("result = %#v, want the cut flow marked interrupted", result)
	}
}

func TestHTTPDriverMarksTheRequestAnInterruptCut(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	dir := t.TempDir()
	flow := filepath.Join(dir, "flow.yaml")
	if err := os.WriteFile(flow, []byte("base_url: "+server.URL+"\nsteps:\n  - name: slow\n    method: GET\n    path: /\n    expect:\n      status: 200\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	spec := DriverSpec{Name: "api", Kind: DriverHTTP, Flow: "flow.yaml"}

	result := RunDriver(ctx, RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Spec: spec})

	if result.Passed || !result.Interrupted {
		t.Fatalf("result = %#v, want the cut request marked interrupted", result)
	}
}

func TestCommandDriverKeepsAFailureWhenAnInterruptComesDuringArtifactCollection(t *testing.T) {
	root, arts := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			if _, err := os.Stat(filepath.Join(arts, "alpha-artifacts")); err == nil {
				cancel()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	spec := DriverSpec{Name: "alpha", Kind: DriverCommand, Run: []string{"sh", "-c", "mkdir -p out && for i in $(seq 1 4000); do echo x > out/f$i.txt; done; echo assertion failed; exit 1"}, Artifacts: []string{"out/*.txt"}}
	res := RunDriver(ctx, RunRequest{Root: root, ArtifactDir: arts, Spec: spec})
	if res.Interrupted && res.Detail == "exit status 1" {
		t.Errorf("command exited 1 on its own, Ctrl-C came during artifact collection, yet it is marked interrupted")
	}
}
