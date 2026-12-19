package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

func TestCodeyProviderIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	pi := filepath.Join(home, "pi-user")
	codey := filepath.Join(home, ".codey", "agent")
	t.Setenv("PI_CODING_AGENT_DIR", pi)
	t.Setenv("CODEY_CODING_AGENT_DIR", "")
	write := func(dir, name, data string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(dir, name string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	write(pi, "auth.json", `{"openai-codex":{}}`)
	write(codey, "auth.json", `{"openai":{},"openai-codex":{}}`)
	write(codey, "models.json", `{"providers":{"codey-example":{}}}`)
	write(codey, "settings.json", `{"defaultProvider":"openai","extensions":["ignored"],"enabledModels":["openai/*"]}`)
	write(codey, "mcp.json", `{"mcpServers":{"outside":{}}}`)
	write(codey, "AGENTS.md", "ignored")
	if !store.IsCLIKind(store.KindCodeyCLI) || DefaultProgram(store.KindCodeyCLI) != "codey" || DefaultProgram(store.KindPiCLI) != "pi" {
		t.Fatal("separate CLI kinds not registered")
	}
	c, err := buildCommand(store.KindCodeyCLI, command{program: "codey"}, llm.Request{Model: "openai/example"}, t.TempDir(), "http://127.0.0.1:1234/mcp", "test-token", nil, "motty_only")
	if err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(c.dir, "codey-agent")
	for _, item := range []string{"CODEY_CODING_AGENT_DIR=" + agent, "PI_CODING_AGENT_DIR=" + agent, "CODEY_CODING_AGENT_SESSION_DIR=" + filepath.Join(agent, "sessions")} {
		if !slices.Contains(c.env, item) {
			t.Fatalf("missing scoped override %s", item)
		}
	}
	for _, arg := range []string{"--no-builtin-tools", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-approve", "--no-session", "builtin:mcp", "openai/example"} {
		if !slices.Contains(c.args, arg) {
			t.Fatalf("missing %s", arg)
		}
	}
	if read(agent, "auth.json") != read(codey, "auth.json") || read(agent, "models.json") != read(codey, "models.json") {
		t.Fatal("did not reuse Codey configuration")
	}
	if got := read(agent, "settings.json"); strings.Contains(got, "extensions") || !strings.Contains(got, "defaultProvider") {
		t.Fatal("settings were not filtered")
	}
	var mcp map[string]json.RawMessage
	raw := read(agent, "mcp.json")
	if err := json.Unmarshal([]byte(raw), &mcp); err != nil {
		t.Fatal(err)
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(mcp["mcpServers"], &servers); err != nil || len(servers) != 1 || servers["motty_only"] == nil {
		t.Fatal("runtime must only load Motty MCP")
	}
	if _, err := os.Stat(filepath.Join(agent, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("imported user context")
	}
	if got := read(codey, "mcp.json"); !strings.Contains(got, "outside") {
		t.Fatal("original MCP configuration was modified")
	}
	p, err := piAgentDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := read(p, "auth.json"); got != read(pi, "auth.json") {
		t.Fatal("Pi no longer reads its own directory")
	}
	override := t.TempDir()
	write(override, "auth.json", `{"test-override":{}}`)
	t.Setenv("CODEY_CODING_AGENT_DIR", override)
	p, err = codeyAgentDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := read(p, "auth.json"); got != read(override, "auth.json") {
		t.Fatal("Codey override ignored")
	}
}

func TestCodeyCatalogLive(t *testing.T) {
	exe := os.Getenv("MOTTY_TEST_CODEY_BINARY")
	if exe == "" {
		t.Skip("set MOTTY_TEST_CODEY_BINARY for a local Codey catalog check")
	}
	list, err := New(store.KindCodeyCLI, exe).Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, m := range list {
		prefix, _, _ := strings.Cut(m.ID, "/")
		count[prefix]++
	}
	t.Logf("OpenAI API=%d; ChatGPT=%d", count["openai"], count["openai-codex"])
	if expect := os.Getenv("MOTTY_TEST_CODEY_PROVIDER"); expect != "" && count[expect] == 0 {
		t.Fatalf("missing provider %q", expect)
	}
}

// TestCodeyScopedMCPLive performs an actual Codey MCP preflight against an
// ephemeral loopback Motty server. It starts no model request.
func TestCodeyScopedMCPLive(t *testing.T) {
	exe := os.Getenv("MOTTY_TEST_CODEY_BINARY")
	if exe == "" {
		t.Skip("set MOTTY_TEST_CODEY_BINARY for local MCP preflight")
	}
	t.Setenv("CODEY_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	ln, err := mcp.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	token := mcp.GenerateToken()
	srv, err := mcp.New(mcp.Config{Token: token, Dispatch: func(context.Context, string, []byte) gate.Result {
		t.Error("test tool must not be invoked")
		return gate.Result{}
	}, Tools: []tools.Spec{{Name: "probe_marker", Description: "Test scope", Schema: json.RawMessage(`{"type":"object"}`)}}})
	if err != nil {
		ln.Close()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-done
	})
	base := command{program: exe}
	c, err := buildCommand(store.KindCodeyCLI, base, llm.Request{}, t.TempDir(), "http://"+ln.Addr().String()+mcp.Path, token, nil, "motty_probe")
	if err != nil {
		t.Fatal(err)
	}
	base.dir, base.env = c.dir, c.env
	if err := verifyCodeyMCP(t.Context(), base, "motty_probe", []string{"probe_marker"}); err != nil {
		t.Fatal(err)
	}
	if err := verifyCodeyMCP(t.Context(), base, "motty_probe", []string{"wrong_tool"}); err == nil {
		t.Fatal("incorrect tool inventory accepted")
	}
}
