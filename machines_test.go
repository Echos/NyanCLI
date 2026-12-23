package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfiguredMachines(t *testing.T) {
	home := t.TempDir()
	old := osHomeDir
	osHomeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { osHomeDir = old })
	if err := os.MkdirAll(filepath.Join(home, ".ssh", "conf.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(home, ".ssh", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("config", "Include conf.d/*\n# Host commented\nHost web db *.example !x\n  HostName 192.0.2.1\nHost=eq\nHost -oProxyCommand=x\nHost off\n")
	write("conf.d/a", "Host inc\n")

	app := defaultAppConfig()
	err := app.mergeTOML(`
[[machines]]
label = "web"
target = "me@web.example"

[[machines]]
label = "off"
enabled = false

[[machines]]
label = "bad"
target = "-oProxyCommand=calc"

[[machines]]
label = "a/b"
`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, mc := range configuredMachines(app) {
		got[mc.Label] = mc.Target
	}
	want := map[string]string{"web": "me@web.example", "inc": "inc", "db": "db", "eq": "eq"}
	if len(got) != len(want) {
		t.Fatalf("machines = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestSSHTargetUnknownMachine(t *testing.T) {
	cfg := Config{App: defaultAppConfig()}
	if _, err := cfg.sshTarget("no-such-machine"); err == nil {
		t.Fatal("設定に無い接続先に繋ごうとした")
	}
}
