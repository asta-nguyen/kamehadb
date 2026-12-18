package mongo

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestShellLaunchKeepsPasswordOutOfArgs(t *testing.T) {
	uri := "mongodb://admin:s3cret@db.example:27017/app?authSource=admin"
	args, env := ShellLaunch(uri)
	for _, a := range args {
		if strings.Contains(a, "s3cret") || strings.Contains(a, "mongodb://") {
			t.Fatalf("connection string leaked into argv: %q", args)
		}
	}
	if len(env) != 1 || env[0] != ShellURIEnv+"="+uri {
		t.Fatalf("env = %q", env)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--nodb", "--shell", "process.env." + ShellURIEnv} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q missing %q", args, want)
		}
	}
}

// With no connection string the shell must not connect anywhere, since
// mongosh alone would try a local default deployment.
func TestShellLaunchEmptyConnection(t *testing.T) {
	args, env := ShellLaunch("")
	if strings.Join(args, " ") != "--nodb --shell" || env != nil {
		t.Fatalf("empty connection string: args=%q env=%q", args, env)
	}
}

// A bundled copy installed before the pin reports another version, so it is
// upgraded instead of being reused as is.
func TestBundledVersion(t *testing.T) {
	dataDir := t.TempDir()
	if v := bundledVersion(dataDir); v != "" {
		t.Fatalf("missing install reported %q", v)
	}
	pkgDir := filepath.Join(bundledInstallDir(dataDir), "node_modules", "mongosh")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"name":"mongosh","version":"2.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if v := bundledVersion(dataDir); v != "2.0.0" || v == MongoshVersion {
		t.Fatalf("bundled version = %q", v)
	}
}

func TestNpmInstallIsPinned(t *testing.T) {
	args := npmInstallArgs("/tmp/x")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "mongosh@"+MongoshVersion) || !strings.Contains(joined, "--save-exact") {
		t.Fatalf("install not pinned: %q", args)
	}
	for _, a := range args {
		if a == "mongosh" {
			t.Fatalf("unpinned package spec in %q", args)
		}
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(MongoshVersion) {
		t.Fatalf("MongoshVersion %q is not an exact version", MongoshVersion)
	}
}

// While an install runs, a copy whose package.json already shows the pinned
// version may still miss dependencies, so callers wait for the install.
func TestResolveWaitsForRunningInstall(t *testing.T) {
	t.Setenv("PATH", "")
	if findMongoshOnPath() != nil {
		t.Skip("mongosh is installed in a fixed location on this machine")
	}
	dataDir := t.TempDir()
	pkgDir := filepath.Join(bundledInstallDir(dataDir), "node_modules", "mongosh")
	binDir := filepath.Join(bundledInstallDir(dataDir), "node_modules", ".bin")
	for _, d := range []string{pkgDir, binDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"version":"`+MongoshVersion+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "mongosh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	installMu.Lock()
	installing, installDone = true, done
	installMu.Unlock()
	t.Cleanup(func() {
		installMu.Lock()
		installing, installResult, installErr = false, nil, nil
		installMu.Unlock()
	})

	got := make(chan *Command, 1)
	go func() {
		cmd, _ := ResolveMongosh(dataDir)
		got <- cmd
	}()
	select {
	case <-got:
		t.Fatal("ResolveMongosh returned while an install was running")
	case <-time.After(100 * time.Millisecond):
	}

	want := &Command{Program: "installed"}
	installMu.Lock()
	installing, installResult, installErr = false, want, nil
	close(done)
	installMu.Unlock()
	select {
	case cmd := <-got:
		if cmd != want {
			t.Fatalf("got %+v, want the install's result", cmd)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ResolveMongosh did not return after the install finished")
	}

	if cmd, err := ResolveMongosh(dataDir); err != nil || cmd == nil || cmd.Program != filepath.Join(binDir, "mongosh") {
		t.Fatalf("after the install, got %+v, %v; want the bundled copy", cmd, err)
	}
}
