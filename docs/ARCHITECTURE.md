# How Video Plus is built

One Go program holds the server, the web app and a SQLite database. FFmpeg is the only outside program it needs.

## Layout

| Path | What it does |
|---|---|
| `cmd/videoplus` | Starts the program |
| `internal/server` | Puts everything together, core routes, webhooks |
| `internal/db` | Opens SQLite, runs migrations, backs up before an upgrade |
| `internal/auth` | Accounts, sessions, API keys, library access |
| `internal/library` | Libraries, scanning, items, files, progress |
| `internal/playback` | Direct play, conversion to HLS, subtitles, artwork |
| `internal/nodes` | Reads files on this computer or a connected one |
| `internal/jobs` | Background work that survives a restart |
| `internal/media` | Finds and runs FFmpeg |
| `internal/module` | The boundary between the core and feature areas |
| `internal/computers` | Joining computers, the owner's domain and other ways in |
| `internal/network` | Accounts that work on several servers. Servers only talk when a person does something. Places in films and episodes are sent shortly after they change, and wait in a queue for a server that is off |
| `internal/video` | Movies and TV. The smallest complete example of a module |
| `internal/all` | One file per module in the build |
| `web/src` | The Svelte web app |
| `web/src/modules/<id>` | A module's pages, found automatically |
| `android` | The Android app: the web app plus its own player and downloads |

## Adding a feature area

Everything an area needs goes in new files, so areas can be built side by side:

1. `internal/<id>/` exports one `module.Module`. It can add library kinds, jobs, routes, migrations and background work.
2. `internal/all/<id>.go` registers it.
3. `web/src/modules/<id>/index.ts` exports a `WebModule` with its pages, menu links and settings.
4. Migrations are `*.sql` files embedded by the module. Table names start with the module id. Never edit a migration that has been merged.

Avoid changing shared files. When the core is missing something, make the smallest general change and describe it in the pull request.

## Libraries with their own page, and private ones

Set `library.Kind.Page` (such as `/photos`) when the poster grid does not suit a media type. The menu then links there, with one link for all its libraries, and its items stay out of Home's recently added. `NoSearch` also keeps them out of the general search.

`library.Service.Create` with an owner makes a private library. `User.LibraryFilter` hides it from everyone else, admins included, unless they are in `user_libraries`. Use that filter in every query that returns library content.

A library with `closed` set is seen only by the accounts in `user_libraries`, admins and its owner included. The adult area uses it: a row there exists only while an account has typed its PIN.

## Rules

- **Library access.** Every query that returns library content uses `User.LibraryFilter`, `library.Service.Item` or `library.Service.File`.
- **Files.** Read library files only through `internal/nodes`. A file may be on another computer, so never join its `Root` with a path or pass it to `os.Open`. Give FFmpeg the value from `Registry.Input`.
- **Items.** Use the shared `items`, `files` and `progress` tables. Put fields only one module needs in `items.extra` or in the module's own table.
- **Pictures and details.** Keep them in `items` and `item_images` as usual. `library/sidecar.go` copies them into each title's folder after any change, so an area writes nothing there itself.
- **Large libraries.** A library can hold 500,000 items. Look up neighbouring files with `library.File.Find`, not by looping over `Siblings`, and page long lists without reading every row in full. `scripts/large-test.py` times the server with a library that size.
- **Routes.** Give every route a summary, request and response type. The API reference at `/api/openapi.json` is made from them.
- **Errors.** Return `httpx` errors with a sentence a person can act on. Anything else is logged and shown as a general message.
- **Memory.** Nothing runs while a module is off. Stream large data. Large optional parts, such as AI models, are downloaded when needed.
- **Dependencies.** No cgo, because every platform is built from one machine. Add a dependency only when writing it ourselves would be worse.
- **Deleting.** Scans never delete. Anything that deletes or replaces a person's files shows a preview first and can be undone.

## Computers in a Video Plus

The main host has the database, accounts and web app, and can use the owner's own domain. Other computers run the same program and join it. Each one can share folders, convert files, or both.

- A joined computer connects out to the main host, so its owner does not open any ports.
- It only gives access to folders its owner chose on that computer.
- `nodes.Node` reads files and `nodes.Worker` converts them. `Local` does both on this computer, and `Remote` does both on a joined one. `nodes.Agent` is the program on the joined computer.
- The connection is a WebSocket, so it passes through proxies. TLS runs inside it with a key pair made by each computer. The join link holds a one-time code and the fingerprint of the main host's key, so traffic is private even on a plain http address. Removing a computer cancels its key.
- A program belongs to another server while `joined.json` names one and no account exists. `run` in `cmd/videoplus/main.go` then starts `nodes.Agent` instead of the main server, on the same port, and switches back when its owner leaves.
- FFmpeg can read and write any file, so a joined computer only accepts the conversion options listed in `internal/nodes/convert.go`. Add an option there when a conversion needs it, but never one that names a file.
- A joined computer only saves, renames or removes files if its owner allowed changes. Even then it only removes files that were first set aside under a `.videoplus-` name (`internal/nodes/replace.go`). A worker can only fetch the files of the conversions it was given.
- When a computer is offline its titles stay in the library, and playing one says that it is offline.

## Copies between linked servers

`internal/network/share.go` gives and `copy.go` takes. The taking server always connects, with requests signed by its key. The giving server checks the owner's choice, the weekly limit and the speed for every file, and sends one file at a time to each server. The taking server checks every path it is given, writes through `os.Root` under a hidden name, and never replaces a file.

`relay.go` passes copies along a chain of up to four links. The far owner must tick "may pass on" and every owner between "pass on to", both off by default. A server in the middle streams the bytes on and stores none, applies its own weekly limit and speed, and cannot be made to loop. Relayed requests use `peer/passed/` paths, so older servers refuse them. Private, closed, photo and adult libraries are never offered, directly or relayed.

Anything that lets a person keep a file calls `auth.Service.Download`, which counts it and applies their limit.

## Working on it

```sh
cd web && npm ci && npm run build && cd ..   # web app, needed once
go run ./cmd/videoplus --data ./data         # http://localhost:8990
go test ./...
cd web && npm run check                      # type check
cd web && npm run dev                        # live reload next to a running server
```
