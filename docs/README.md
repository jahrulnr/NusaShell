# NusaShell documentation

Start with the [NusaShell Guide](index.md) for installation and task-based tutorials. It covers model providers, ACP agents, projects, chat channels, browser tools, and scheduled automations.

## Developer reference

- [CLI guide](cli-guide.md) — installation, setup, providers, agents, and service commands.
- [NusaBoss watchers](watchers.md) — safe check catalog, legacy migration, and UI behavior.
- [Architecture](architecture.md) — layers, ownership, and the path of a conversation turn.
- [Domain model](domain-model.md) — conversations, providers, agents, tools, and invariants.
- [Adapters](adapters.md) — provider protocols and available tools.
- [Persistence](persistence.md) — conversation files, settings, and local storage.
- [Risk surfaces](risk-surfaces.md) — the disclosure inventory: every choice that can weaken safety, privacy, or cost, and the sentence that states its consequence.
- [Extending NusaShell](extending.md) — adding a provider adapter or tool.
- [WebSocket protocol](api/websocket.md) — frames and streaming conversation events.

The guides are Markdown in this directory. Edit the relevant tutorial with product changes; CI checks the site on pull requests and, when the guide inputs change, publishes it to [GitHub Pages](https://jahrulnr.github.io/NusaShell/) as part of release publication.

## Preview the guide locally

Install the pinned documentation toolchain in a virtual environment outside the repository, which keeps the tree free of generated files:

```bash
python3 -m venv ~/.cache/nusashell-docs-venv
source ~/.cache/nusashell-docs-venv/bin/activate
python -m pip install -r requirements-docs.txt
```

Then run `make docs-serve` for a live preview or `make docs-build` to run the same strict build used by CI. `make check` and `make check-full` include this documentation validation; it runs in a disposable copy so `.cache/` and `site/` do not appear in the repository tree. Add new pages to `zensical.toml` so they appear in the navigation. Keep product tutorials under `docs/tutorials/` and update them alongside behavior changes.
