package main

import (
	"strings"
	"testing"
	"time"
)

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func TestYtdlpArgsNoPO(t *testing.T) {
	pot := potConfig{}
	args := ytdlpArgs(pot, ytdlpAttempt{Name: "android", ClientArg: "android", Timeout: 30 * time.Second}, "abc123XYZ_-")
	joined := strings.Join(args, " ")
	for _, banned := range []string{"--plugin-dirs", "bgutilscript", "--js-runtimes"} {
		if strings.Contains(joined, banned) {
			t.Errorf("no-PO args must not contain %q: %v", banned, args)
		}
	}
	if !containsArg(args, "youtube:player_client=android") {
		t.Errorf("expected player_client arg: %v", args)
	}
	if args[len(args)-1] != "https://www.youtube.com/watch?v=abc123XYZ_-" {
		t.Errorf("last arg should be the watch URL: %v", args)
	}
}

func TestYtdlpArgsWithPO(t *testing.T) {
	pot := potConfig{PluginDir: "/opt/pot/plugins", ScriptPath: "/opt/pot/server", DenoPath: "/usr/local/bin/deno"}
	if !pot.Enabled() {
		t.Fatal("pot should be enabled with plugin dir + script path")
	}
	args := ytdlpArgs(pot, ytdlpAttempt{Name: "web-pot", ClientArg: "web_safari,mweb,web", Timeout: 120 * time.Second}, "jNQXAC9IVRw")
	for _, want := range []string{
		"--plugin-dirs", "/opt/pot/plugins",
		"--js-runtimes", "deno:/usr/local/bin/deno",
		"youtube:player_client=web_safari,mweb,web",
		"youtubepot-bgutilscript:server_home=/opt/pot/server",
	} {
		if !containsArg(args, want) {
			t.Errorf("PO args missing %q: %v", want, args)
		}
	}
}

func TestYtdlpAttemptsPO(t *testing.T) {
	plain := ytdlpAttemptsFor(potConfig{})
	for _, a := range plain {
		if a.Name == "web-pot" {
			t.Fatal("web-pot attempt must not exist without PO configured")
		}
		if a.Timeout != 30*time.Second {
			t.Errorf("plain attempt %s timeout = %v, want 30s", a.Name, a.Timeout)
		}
	}
	withPO := ytdlpAttemptsFor(potConfig{PluginDir: "/p", ScriptPath: "/s"})
	var potAtt *ytdlpAttempt
	for i, a := range withPO {
		if a.Name == "web-pot" {
			potAtt = &withPO[i]
		}
		if a.Name == "web" && a.Timeout < 60*time.Second {
			t.Errorf("web attempt with PO needs a longer timeout for cold script generation, got %v", a.Timeout)
		}
	}
	if potAtt == nil {
		t.Fatal("web-pot attempt missing with PO configured")
	}
	if potAtt.Timeout < 60*time.Second {
		t.Errorf("web-pot timeout = %v, want >= 60s", potAtt.Timeout)
	}
}

func TestLoadPotConfigEnv(t *testing.T) {
	t.Setenv("YTDLP_PLUGIN_DIR", "/x/plugins")
	t.Setenv("POT_SCRIPT_PATH", "/x/server")
	t.Setenv("DENO_PATH", "/x/deno")
	p := loadPotConfig()
	if p.PluginDir != "/x/plugins" || p.ScriptPath != "/x/server" || p.DenoPath != "/x/deno" {
		t.Errorf("loadPotConfig = %+v", p)
	}
	if (potConfig{PluginDir: "/only"}).Enabled() {
		t.Error("plugin dir alone must not enable PO (script path also required)")
	}
}
