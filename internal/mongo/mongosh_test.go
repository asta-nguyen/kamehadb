package mongo

import (
	"strings"
	"testing"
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

func TestShellLaunchEmptyConnection(t *testing.T) {
	if args, env := ShellLaunch(""); args != nil || env != nil {
		t.Fatalf("empty connection string: args=%q env=%q", args, env)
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
	if strings.Count(MongoshVersion, ".") != 2 || strings.ContainsAny(MongoshVersion, "^~*x") {
		t.Fatalf("MongoshVersion %q is not an exact version", MongoshVersion)
	}
}
