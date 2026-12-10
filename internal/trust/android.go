package trust

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DriverAndroid builds and installs an Android app, records the screen, and
// runs a Maestro flow against it.
const DriverAndroid = "android"

const (
	defaultAndroidTask = ":app:assembleDebug"
	defaultAndroidAPK  = "app/build/outputs/apk/debug/*.apk"
	androidBootTimeout = 5 * time.Minute
)

// androidCleanupTimeout bounds each cleanup stage after the flow.
var androidCleanupTimeout = 2 * time.Minute

// androidShutdownTimeout bounds the wait for a killed emulator to leave adb.
var androidShutdownTimeout = time.Minute

type toolRunner interface {
	Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error)
	// Start runs a background process; done closes when it exits.
	Start(ctx context.Context, dir string, env []string, name string, args ...string) (stop func() error, done <-chan struct{}, err error)
}

type osTools struct{}

func (osTools) Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	return cmd.CombinedOutput()
}

func (osTools) Start(ctx context.Context, dir string, env []string, name string, args ...string) (func() error, <-chan struct{}, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(done) }()
	return func() error {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		return waitErr
	}, done, nil
}

var (
	androidTools    toolRunner = osTools{}
	androidBootPoll            = 2 * time.Second
)

// androidTool finds an SDK or Maestro binary on PATH, then in the usual
// install locations, and falls back to the bare name.
func androidTool(name string) string {
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	home, _ := os.UserHomeDir()
	var dirs []string
	for _, sdk := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), filepath.Join(home, "Android", "Sdk")} {
		if sdk != "" {
			dirs = append(dirs, filepath.Join(sdk, "platform-tools"), filepath.Join(sdk, "emulator"))
		}
	}
	dirs = append(dirs, filepath.Join(home, ".maestro", "bin"))
	for _, dir := range dirs {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return filepath.Join(dir, name)
		}
	}
	return name
}

type androidRun struct {
	ctx           context.Context
	parent        context.Context
	cancelCleanup context.CancelFunc
	req           RunRequest
	log           bytes.Buffer
	adb           string
	extra         []string
}

func (r *androidRun) run(dir string, env []string, name string, args ...string) ([]byte, error) {
	fmt.Fprintf(&r.log, "$ %s %s\n", filepath.Base(name), strings.Join(args, " "))
	out, err := androidTools.Run(r.ctx, dir, env, name, args...)
	if !bytes.Contains([]byte(strings.Join(args, " ")), []byte("screencap")) {
		r.log.Write(out)
	}
	if err != nil {
		fmt.Fprintf(&r.log, "(%v)\n", err)
	}
	return out, err
}

// detach starts a cleanup stage on a fresh context the driver timeout does
// not cancel, so a timed out flow still keeps its recording and screenshot.
// Each stage gets its own budget, so a hung pull cannot starve the emulator
// shutdown that follows it.
func (r *androidRun) detach() {
	if r.cancelCleanup != nil {
		r.cancelCleanup()
	}
	r.ctx, r.cancelCleanup = context.WithTimeout(context.WithoutCancel(r.parent), androidCleanupTimeout)
}

func (r *androidRun) adbArgs(args ...string) []string {
	return append(append([]string{}, r.extra...), args...)
}

type androidDriver struct{}

func (androidDriver) Run(ctx context.Context, req RunRequest) DriverResult {
	r := &androidRun{ctx: ctx, parent: ctx, req: req, adb: androidTool("adb")}
	result := r.drive()
	if r.cancelCleanup != nil {
		r.cancelCleanup()
	}
	logPath := filepath.Join(req.ArtifactDir, req.Spec.Name+".log")
	if err := os.WriteFile(logPath, r.log.Bytes(), 0o644); err == nil {
		result.Artifacts = append([]string{logPath}, result.Artifacts...)
	}
	return result
}

func (r *androidRun) drive() DriverResult {
	spec, root := r.req.Spec, r.req.Root
	serial := r.connectedDevice()
	if serial == "" && spec.AVD == "" {
		return DriverResult{Detail: "no Android device connected and no avd configured for driver " + spec.Name, Environment: true}
	}
	// Build before booting an emulator: both are CPU-heavy, and a starved
	// emulator shows "isn't responding" dialogs over the app under test.
	appDir := filepath.Join(root, filepath.FromSlash(spec.App))
	task := spec.Task
	if task == "" {
		task = defaultAndroidTask
	}
	if _, err := r.run(appDir, nil, filepath.Join(appDir, "gradlew"), task); err != nil {
		return DriverResult{Detail: fmt.Sprintf("gradle %s failed: %v", task, err), Interrupted: r.cut()}
	}
	apk, err := findAPK(appDir, spec.APK)
	if err != nil {
		return DriverResult{Detail: err.Error()}
	}
	// A device seen before the build may have left during it, such as an
	// emulator another driver was still shutting down.
	if serial != "" && !r.listed(serial, "device") {
		if spec.AVD == "" {
			return DriverResult{Detail: fmt.Sprintf("Android device %s disconnected during the build; reconnect it, or set avd on driver %s so it boots its own emulator", serial, spec.Name), Environment: true}
		}
		serial = ""
	}
	if serial == "" {
		booted, stopEmulator, err := r.bootAVD()
		if err != nil {
			return DriverResult{Detail: err.Error(), Environment: true, Interrupted: r.cut()}
		}
		serial = booted
		r.extra = []string{"-s", serial}
		defer func() {
			r.detach()
			_, _ = r.run(root, nil, r.adb, r.adbArgs("emu", "kill")...)
			_ = stopEmulator()
			r.waitGone(booted)
		}()
		r.settle()
	} else {
		r.extra = []string{"-s", serial}
	}
	if out, err := r.run(root, nil, r.adb, r.adbArgs("install", "-r", apk)...); err != nil {
		return DriverResult{Detail: fmt.Sprintf("adb install failed: %v", err), Environment: deviceMissing(string(out)), Interrupted: r.cut()}
	}

	var artifacts []string
	remote := "/sdcard/gtrust-" + spec.Name + ".mp4"
	stopRecording, _, recordErr := androidTools.Start(r.ctx, root, nil, r.adb, r.adbArgs("shell", "screenrecord", "--time-limit", "180", remote)...)
	if recordErr != nil {
		fmt.Fprintf(&r.log, "(screenrecord did not start: %v)\n", recordErr)
	}

	junit := filepath.Join(r.req.ArtifactDir, spec.Name+"-junit.xml")
	args := []string{"test", filepath.Join(root, filepath.FromSlash(spec.Flow)), "--format", "junit", "--output", junit, "--test-output-dir", filepath.Join(r.req.ArtifactDir, spec.Name+"-maestro")}
	if serial != "" {
		args = append([]string{"--device", serial}, args...)
	}
	for _, key := range sortedEnvKeys(r.req.Env) {
		args = append(args, "-e", key+"="+r.req.Env[key])
	}
	env := []string{"MAESTRO_CLI_NO_ANALYTICS=1", "MAESTRO_CLI_ANALYSIS_NOTIFICATION_DISABLED=true"}
	_, flowErr := r.run(root, env, androidTool("maestro"), args...)
	// Decide now: cleanup below ignores a later Ctrl-C, which must not turn
	// a flow that already failed into an interrupted one.
	flowCut := flowErr != nil && r.cut()
	var cases []CaseResult
	if _, err := os.Stat(junit); err == nil {
		artifacts = append(artifacts, junit)
		cases = readJUnitFiles([]string{junit}, func(format string, args ...any) { fmt.Fprintf(&r.log, format, args...) })
	}

	r.detach()
	if stopRecording != nil {
		_, _ = r.run(root, nil, r.adb, r.adbArgs("shell", "pkill", "-INT", "screenrecord")...)
		_ = stopRecording()
		video := filepath.Join(r.req.ArtifactDir, spec.Name+".mp4")
		if _, err := r.run(root, nil, r.adb, r.adbArgs("pull", remote, video)...); err == nil {
			artifacts = append(artifacts, video)
		}
		_, _ = r.run(root, nil, r.adb, r.adbArgs("shell", "rm", "-f", remote)...)
	}
	if png, err := r.run(root, nil, r.adb, r.adbArgs("exec-out", "screencap", "-p")...); err == nil && len(png) > 0 {
		shot := filepath.Join(r.req.ArtifactDir, spec.Name+"-final.png")
		if os.WriteFile(shot, png, 0o644) == nil {
			artifacts = append(artifacts, shot)
		}
	}

	if flowErr != nil {
		return DriverResult{Detail: fmt.Sprintf("maestro flow %s failed: %v", spec.Flow, flowErr), Artifacts: artifacts, Cases: cases, Interrupted: flowCut}
	}
	return DriverResult{Passed: true, Artifacts: artifacts, Cases: cases}
}

// bootAVD boots the configured AVD headless and returns its serial and a
// function that shuts it down.
func (r *androidRun) bootAVD() (string, func() error, error) {
	stop, exited, err := androidTools.Start(r.ctx, r.req.Root, nil, androidTool("emulator"), "-avd", r.req.Spec.AVD, "-no-window", "-no-audio", "-no-boot-anim", "-no-snapshot-save")
	if err != nil {
		return "", nil, fmt.Errorf("start emulator %s: %w", r.req.Spec.AVD, err)
	}
	deadline := time.Now().Add(androidBootTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			_ = stop()
			return "", nil, fmt.Errorf("emulator %s exited before it finished booting; check the avd name with 'emulator -list-avds'", r.req.Spec.AVD)
		default:
		}
		out, err := r.run(r.req.Root, nil, r.adb, "shell", "getprop", "sys.boot_completed")
		if err == nil && strings.TrimSpace(string(out)) == "1" {
			if serial := r.connectedDevice(); serial != "" {
				return serial, stop, nil
			}
		}
		time.Sleep(androidBootPoll)
	}
	_ = stop()
	return "", nil, fmt.Errorf("emulator %s did not finish booting within %s", r.req.Spec.AVD, androidBootTimeout)
}

// settle makes a freshly booted emulator predictable: no system error dialogs
// over the app, no animations, and no dialog left open from the boot.
func (r *androidRun) settle() {
	for _, args := range [][]string{
		{"shell", "settings", "put", "global", "hide_error_dialogs", "1"},
		{"shell", "settings", "put", "global", "window_animation_scale", "0"},
		{"shell", "settings", "put", "global", "transition_animation_scale", "0"},
		{"shell", "settings", "put", "global", "animator_duration_scale", "0"},
		{"shell", "am", "broadcast", "-a", "android.intent.action.CLOSE_SYSTEM_DIALOGS"},
	} {
		_, _ = r.run(r.req.Root, nil, r.adb, r.adbArgs(args...)...)
	}
}

// cut reports whether Ctrl-C cancelled the driver (a timeout is a deadline,
// not an interrupt).
func (r *androidRun) cut() bool { return errors.Is(r.ctx.Err(), context.Canceled) }

// deviceMissing reports whether adb output says the device itself is gone or
// not ready yet (its package service still starting after boot), as opposed
// to the app being refused.
func deviceMissing(out string) bool {
	out = strings.ToLower(out)
	for _, sign := range []string{"device '", "no devices/emulators found", "device offline", "device not found", "failure calling service package"} {
		if strings.Contains(out, sign) && !strings.Contains(out, "install_failed") {
			return true
		}
	}
	return false
}

// waitGone waits until adb no longer lists serial, so the next driver does
// not pick up an emulator that is still shutting down.
func (r *androidRun) waitGone(serial string) {
	deadline := time.Now().Add(androidShutdownTimeout)
	for time.Now().Before(deadline) {
		if !r.listed(serial, "") {
			return
		}
		time.Sleep(androidBootPoll)
	}
	fmt.Fprintf(&r.log, "(emulator %s still listed by adb after %s)\n", serial, androidShutdownTimeout)
}

// listed reports whether adb lists serial, in state when it is not empty.
// An adb failure counts as not listed.
func (r *androidRun) listed(serial, state string) bool {
	out, err := r.run(r.req.Root, nil, r.adb, "devices")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if s, st, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok && s == serial && (state == "" || st == state) {
			return true
		}
	}
	return false
}

func (r *androidRun) connectedDevice() string {
	out, err := r.run(r.req.Root, nil, r.adb, "devices")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if serial, state, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok && state == "device" {
			return serial
		}
	}
	return ""
}

func findAPK(appDir, pattern string) (string, error) {
	if pattern == "" {
		pattern = defaultAndroidAPK
	}
	matches, err := filepath.Glob(filepath.Join(appDir, filepath.FromSlash(pattern)))
	if err != nil || len(matches) == 0 {
		return "", fmt.Errorf("no APK matches %s under %s after the build", pattern, appDir)
	}
	var newest string
	var newestTime time.Time
	for _, match := range matches {
		info, err := os.Stat(match)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if newest == "" || info.ModTime().After(newestTime) {
			newest, newestTime = match, info.ModTime()
		}
	}
	if newest == "" {
		return "", fmt.Errorf("no readable APK matches %s under %s after the build", pattern, appDir)
	}
	return newest, nil
}

func sortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
