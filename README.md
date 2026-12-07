# Argus

Argus runs AI development work in parallel and calls its owner only when a decision is needed.

A scheduler written in code holds the state of all work in PostgreSQL.
Each pipeline step runs as one short agent session on a registered device.
The owner adds work, answers inbox cards and confirms releases.

## Status

Stage 1 is under construction. Nothing is released yet.

## Development

[mise](https://mise.jdx.dev) is the only prerequisite.

```sh
mise install
mise run check
```
