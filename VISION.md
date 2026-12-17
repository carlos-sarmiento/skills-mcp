# Vision

skills-mcp is the one place the operator's agents get their skills from. The owner points
it at git repositories, sees every skill they contain, and decides in one grid
which agent gets which skill. Agents receive exactly that set over MCP, and it
changes the moment the owner changes it. An agent can also search every skill, try
one for a session and keep it, each step behind a grant the owner approves for
that one skill.

Skills from outside the internal git hosts are treated as untrusted: every new commit is
reviewed by a model before any agent can read it, and one suspicious skill keeps
the whole repository away from agents until the owner looks.

## Non-goals

- Skills that an MCP server ships for its own tools. Those stay with that server.
- Editing skills. Skills are changed in their repositories.
- Serving anything but skills. The only agent tools on `/mcp` find, try and
  keep skills.
