# Codey CLI in Motty

In Settings → AI assistant → Add provider, select **Codey CLI**. Leave the
path blank to discover `codey`, or enter the path to the installed launcher.
Existing **Pi CLI** providers are unchanged. If you previously pointed a Pi
entry at Codey, add the new Codey provider and select it in the conversation
instead of changing the Pi entry.

Codey reads its existing login and models from `~/.codey/agent`, or
`CODEY_CODING_AGENT_DIR` if explicitly configured. Refresh models to see
the CLI's catalog. An `openai/…` entry uses your OpenAI API account;
`openai-codex/…` uses the separate ChatGPT/Codex sign-in. Listing a model does
not verify inference access. Use **Sign in** and Codey's `/login` only if you
need to add a credential.

Motty runs requests and discovery in private directories. It does not load
Codey's global extensions, skills, project instructions or MCP servers.
Only the current Motty request receives Motty's scoped MCP tools and requires
its usual approvals.
