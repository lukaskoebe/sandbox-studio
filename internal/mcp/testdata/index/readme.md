# Chat MCP server

An MCP server for chat workspaces. See [Installation](docs/02-installation.md) and
[Configuration](./docs/03-usage.md), or the [site](https://example.com/docs.md).

## Claude Desktop

**Option 1: a user token**
``` json
{
  "mcpServers": {
    "chat": {
      "command": "npx",
      "args": [
        "-y",
        "chat-mcp-server@latest",
        "--transport",
        "stdio"
      ],
      "env": {
        "CHAT_USER_TOKEN": "xoxp-..."
      }
    }
  }
}
```

**Option 2: Docker**
```json
{
  "mcpServers": {
    "chat": {
      "command": "docker",
      "args": ["run", "-i", "--rm", "-e", "CHAT_USER_TOKEN", "ghcr.io/example/chat-mcp-server"],
      "env": {"CHAT_USER_TOKEN": "xoxp-..."}
    }
  }
}
```

**Option 3: through a proxy**
```jsonc
{
  // a remote one, through mcp-remote
  "mcpServers": {
    "chat": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "https://chat.example.com/sse", "--header", "Authorization: Bearer ${CHAT_API_KEY}"],
    },
  }
}
```

**VS Code**
```json
"servers": {
  "chat-remote": {
    "type": "http",
    "url": "https://chat.example.com/mcp",
    "headers": {"Authorization": "Bearer ${input:chat_key}"}
  }
}
```

**Python**
```
{"mcpServers": {"chat-py": {"command": "uvx", "args": ["--from", "chat-mcp-py", "chat-mcp"], "env": {"CHAT_URL": "https://chat.example.com"}}}}
```

```bash
npx -y chat-mcp-server --help
```
