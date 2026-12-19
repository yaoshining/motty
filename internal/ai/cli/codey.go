package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"motty/internal/ai/llm"
)

var codeyAdapter = adapter{
	program:  "codey",
	required: []string{"--print", "--mode", "--no-builtin-tools", "--no-extensions", "--extension", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-approve", "--no-session", "--offline"},
	help:     []string{"--no-extensions", "--no-builtin-tools", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-approve", "--no-session", "--offline", "--help"},
}

// Keep Codey's configuration independent of Motty's Pi provider. Use the
// Codey-specific override for its source, and force it for each private child
// so a GUI environment override cannot redirect the child out of isolation.
func codeyUserAgentDir() string {
	if dir := strings.TrimSpace(os.Getenv("CODEY_CODING_AGENT_DIR")); dir != "" {
		return expandTilde(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codey", "agent")
}

func codeyRuntimeEnv(agent string) []string {
	return []string{
		"CODEY_CODING_AGENT_DIR=" + agent, "PI_CODING_AGENT_DIR=" + agent,
		"CODEY_CODING_AGENT_SESSION_DIR=" + filepath.Join(agent, "sessions"),
		"PI_CODING_AGENT_SESSION_DIR=" + filepath.Join(agent, "sessions"),
		"PI_SKIP_VERSION_CHECK=1", "PI_TELEMETRY=0", "PI_OFFLINE=1",
	}
}

func codeyProbe(ctx context.Context, c *command) error {
	key := probeCacheKey(codeyAdapter, *c)
	if cached, ok := probeCache.Load(key); ok {
		entry := cached.(probeResult)
		c.version, c.flavor = entry.version, entry.flavor
		return nil
	}
	dir, err := os.MkdirTemp("", "motty-codey-probe-")
	if err != nil {
		return errors.New("cli: runtime_directory_failed")
	}
	defer os.RemoveAll(dir)
	check := *c
	check.dir = dir
	check.env = append(append([]string{}, c.env...), codeyRuntimeEnv(dir)...)
	defer probeCache.Delete(probeCacheKey(codeyAdapter, check))
	if err := probeAdapter(ctx, codeyAdapter, &check); err != nil {
		return err
	}
	c.version, c.flavor = check.version, check.flavor
	probeCache.Store(key, probeResult{version: c.version, flavor: c.flavor})
	return nil
}

func codeyAgentDir(dir string) (string, error) {
	agent := filepath.Join(dir, "codey-agent")
	if err := os.MkdirAll(agent, 0o700); err != nil {
		return "", errors.New("cli: runtime_config_failed")
	}
	if source := codeyUserAgentDir(); source != "" {
		for _, file := range []string{"auth.json", "models.json"} {
			if err := piShareFile(filepath.Join(source, file), filepath.Join(agent, file)); err != nil {
				return "", err
			}
		}
		if err := piModelSettings(filepath.Join(source, "settings.json"), filepath.Join(agent, "settings.json")); err != nil {
			return "", err
		}
	}
	return agent, nil
}

func codeyIsolationArgs() []string {
	return []string{"--no-extensions", "--no-builtin-tools", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-approve", "--no-session"}
}

func codeyModels(ctx context.Context, c command) ([]string, error) {
	agent, err := codeyAgentDir(c.dir)
	if err != nil {
		return nil, err
	}
	c.env = append(c.env, codeyRuntimeEnv(agent)...)
	c.args = append(append([]string{}, c.args...), "--mode", "rpc")
	c.args = append(c.args, codeyIsolationArgs()...)
	return piWireModels(ctx, c)
}

func buildCodeyCommand(c command, req llm.Request, images []string, dir, url, token, server string) (command, error) {
	agent, err := codeyAgentDir(dir)
	if err != nil {
		return command{}, err
	}
	if err := writePiMCP(agent, server, url, token); err != nil {
		return command{}, err
	}
	c.env = append(c.env, codeyRuntimeEnv(agent)...)
	c.args = append(c.args, "--print", "--mode", "json")
	c.args = append(c.args, codeyIsolationArgs()...)
	c.args = append(c.args, "--extension", "builtin:mcp")
	for _, file := range images {
		c.args = append(c.args, "@"+file)
	}
	if req.Model != "" && req.Model != "default" {
		c.args = append(c.args, "--model", req.Model)
	}
	return c, nil
}

func verifyCodeyMCP(ctx context.Context, c command, server string, want []string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	c.args = append(append([]string{}, c.args...), "mcp", "list", "--json")
	c.input = ""
	out := &boundedWriter{limit: 4 << 20, strict: true, cancel: cancel}
	_, err := runCommand(ctx, c, out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var report struct {
		Servers []struct {
			Name  string   `json:"name"`
			State string   `json:"state"`
			Tools []string `json:"tools"`
		} `json:"servers"`
	}
	if err != nil || json.Unmarshal(out.data, &report) != nil {
		return compatibilityFailure(codeyAdapter.program, c, "mcp list --json", "unavailable", "")
	}
	if len(report.Servers) != 1 || report.Servers[0].Name != server || report.Servers[0].State != "connected" || !sameTools(report.Servers[0].Tools, want) {
		return compatibilityFailure(codeyAdapter.program, c, "mcp list --json", "not_applied", "scoped tools")
	}
	return nil
}
