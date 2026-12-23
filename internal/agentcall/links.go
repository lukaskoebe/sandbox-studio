package agentcall

// linksHelp is `studio links`: the places in Studio an agent's message can link to. The web UI
// resolves the same grammar (web/src/lib/studio-links.ts); keep the two in step.
const linksHelp = `Point the user at a place in Studio with a Markdown link whose address starts with
studio:, such as [the rule](studio:network/rule?host=github.com). Studio shows it as a button
labelled after the place, not your text, and only in your own messages. A link opens a page and
changes nothing; one Studio doesn't know stays plain text.

  studio:network                     the network rules
  studio:network/rule?host=<host>    the rules for a host
  studio:network/requests            the requests waiting for the user
  studio:network/activity            the connections made
  studio:mcp                         the MCP servers
  studio:mcp/<slug>                  an MCP server and its tools
  studio:secrets                     the secrets (names, never values)
  studio:memory                      the environment's memory
  studio:computer/<name>             a computer
  studio:computer/<name>/<tab>       its terminal, browser, preview, files, changes or details
  studio:teammate/<name>             a teammate
  studio:teammate/<name>/<view>      its tasks, memory, repository or settings
  studio:review/<id>                 a code review
  studio:settings/<section>          general, updates, templates, runtime, ports, remote, studios,
                                     environment, providers, forges, mcp, appearance or
                                     notifications
  studio:activity                    what happened in the environment`
