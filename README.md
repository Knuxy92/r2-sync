# r2-sync

A terminal UI that syncs your config folders to Cloudflare R2 — push/pull/diff across machines without git, plus quick expiring share links by drag & drop. For Windows and Linux.

## Features

- **Push / Pull / Diff** per root folder, compared by SHA-256 against a per-prefix manifest. Neither side deletes by default: Push removes remote-only files from remote and from the manifest, and Pull removes local-only copies from this machine, only after explicit confirmation in the delete prompt and the operation modal. Push then cleans up orphaned objects from those deletions whose SHA is no longer referenced by any manifest entry.
- **Built-in roots:** `Skills/` (`~/.agents/skills`) and `Config/` (`~/.config/opencode`, only `AGENTS.md` and `opencode.jsonc`). Add your own roots via `config.yaml`.
- **First-run setup on the Welcome screen:** if R2 settings are missing you get a form (secret masked), it writes `.env` for you (0600). No terminal prompts, no secret echoed.
- **Drag & drop sharing:** drop a file or folder onto the terminal, pick an expiry (1h–7d), get a presigned download link. Sensitive/junk paths (`.env`, `.pem`/`.key`, `node_modules`, `dist`, …) are excluded by policy. Click anywhere on the link line (or press `c`) to copy it — uses the system clipboard tool (`wl-copy`/`xclip`/`xsel` on Linux, `pbcopy` on macOS, `clip` on Windows) and falls back to terminal OSC 52 with a visible warning if no tool is available — `d` revokes it.
- **Single static binary**, no runtime dependencies.

## Requirements

- A Cloudflare R2 bucket and an API token (access key ID, secret access key, account ID, bucket name).
- Building from source only: Go 1.27+.

## Installation

Download a binary from [Releases](https://github.com/Knuxy92/r2-sync/releases/latest) — `r2-sync.exe` for Windows, `r2-sync-linux-amd64.tar.gz` for Linux (or `r2-sync-linux-amd64` then `chmod +x r2-sync-linux-amd64`). Releases are built automatically by GitHub Actions when a `v*` tag is pushed.

Or build it yourself:

```bash
git clone https://github.com/Knuxy92/r2-sync.git
cd r2-sync
go build -o r2-sync ./cmd/r2-sync
# Windows: go build -o r2-sync.exe ./cmd/r2-sync
```

## Usage

```bash
./r2-sync
```

Expected: the Welcome screen with your roots and the R2 connection status. If your `.env` is incomplete, the same screen shows a setup banner — press `s` and fill in the form.

```text
r2-sync                                        * R2 connected
Welcome back, <user>. Last sync 12 minutes ago

> Skills      ~/.agents/skills
  Config      ~/.config/opencode

Drag Drop Here To Share File / Folder
──────────────────────────────────────────────────────────────
j/k move  enter open  q quit
```

Key ideas: `tab` switches root, `p` pushes, `P` pulls (both ask for confirmation first), `r` refreshes. Drop a file/folder anywhere on the Home or list screen to share it.

On Push, if the push scope — selected files, or all descendants of the current folder when no files are selected — contains remote-only entries (present in the remote manifest but missing locally), a delete confirmation screen opens before the normal Push modal. It shows the count and list of missing-local paths:

- `[y] delete on remote` — marks them for deletion and continues to the normal Push confirmation modal, which shows the delete count; pressing `enter` removes those manifest entries and deletes orphaned objects on remote where no remaining manifest entry references the same SHA.
- `[n] keep remote` — does not delete; continues to the Push modal if there are files to upload, otherwise shows `nothing to push`.
- `[esc] cancel` — cancels with nothing changed.

On Pull, if the pull scope contains local-only entries (present on this machine but absent from the remote manifest — for example a file deleted from another machine, or a new local file that was never pushed), a delete confirmation screen opens before the normal Pull modal:

- `[y] delete local` — marks the local copies for deletion and continues to the Pull modal, which shows the delete count; pressing `enter` removes those files from this machine only (remote and manifest are untouched).
- `[n] keep local` — keeps the local files; continues to the Pull modal if there are files to download, otherwise shows `nothing to pull`.
- `[esc] cancel` — cancels with nothing changed.

Nothing is deleted by default: deletion only happens after `[y]` in the action-specific delete prompt and `enter` in the Push/Pull modal, and only applies to remote-only entries (Push) or local-only entries (Pull) in the chosen scope. Other files are unaffected, objects still referenced by another manifest entry are kept, and orphan object cleanup on Push is best-effort per SHA. Result messages include the deleted count: `push done: uploaded X, deleted Y, failed Z` and `pull done: downloaded X, deleted Y, failed Z`. Empty folders left behind by a Pull delete are removed best-effort.

## Configuration

Settings come from environment variables and/or a `.env` file (next to the executable or in the working directory; environment variables win). Never commit `.env`.

| Variable | Description |
| --- | --- |
| `R2_ACCESS_KEY_ID` | R2 API token access key ID |
| `R2_SECRET_ACCESS_KEY` | R2 API token secret |
| `R2_BUCKET_NAME` | Target bucket (legacy spelling `R2_BUGET_NAME` also accepted) |
| `ACCOUNT_ID` | Cloudflare account ID |

Example `.env`:

```dotenv
R2_ACCESS_KEY_ID=<your-access-key-id>
R2_SECRET_ACCESS_KEY=<your-secret-access-key>
R2_BUCKET_NAME=<your-bucket>
ACCOUNT_ID=<your-account-id>
```

Optional `config.yaml` (same lookup as `.env`) adds custom sync roots and tunes share exclusions:

```yaml
custom:
  - title: Projects
    des: My project files
    config:
      pathTarget: ~/Projects       # local source folder (push)
      pullPath: ~/dev/Projects     # optional: pull destination (default ~/<title>)

share:
  exclude:
    nodeModules: false   # rules: envFiles, secretKeys, vcs, nodeModules,
                          # buildOutputs, pythonCache, osJunk, logsTemp
                          # (.env and .pem/.key are always excluded)
```

Details (Thai): [plan/usage.md](./plan/usage.md).

## Troubleshooting

- **`config.yaml` is broken** — the app still opens in degraded mode using the built-in roots, with a warning shown on the Welcome screen. Fix the file (or remove it) and restart.
- **`* R2 disconnected`** — settings are present but the probe failed. Press `s` on the Welcome screen and check the keys.
- **Program exits with a missing-keys hint** — you ran it without a terminal. Run it in a terminal, or create `.env` / set the environment variables first.
- **Drag & drop does nothing** — your terminal must support bracketed paste (Windows Terminal, VS Code terminal, iTerm2, …). Otherwise copy the path (`Copy as path` in Explorer) and press `Ctrl+V` in the window.
- **Copy link does nothing on Ubuntu/Linux** — install a clipboard tool for your session: `sudo apt install wl-clipboard` (Wayland) or `sudo apt install xclip` (X11). Without one the app falls back to terminal OSC 52, which many terminals ignore, and shows a warning instead of claiming success. Clicking anywhere on the `Link:` line or pressing `c` copies.
- **macOS** — not tested yet.

## Contributing

Open an issue before large changes. Before sending a pull request, run the tests:

```bash
go test ./...
```

## License

[MIT](./LICENSE)