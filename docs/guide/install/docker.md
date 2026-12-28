# Install with Docker

The image is `ghcr.io/asticore/videoplus`. It includes FFmpeg.

## Run it

```
docker run -d --name videoplus -p 8990:8990 -v ./config:/config -v /path/to/media:/media ghcr.io/asticore/videoplus
```

- `-p 8990:8990` opens the web app on port 8990.
- `-v ./config:/config` keeps the database and settings. The app stores them in `/config`.
- `-v /path/to/media:/media` gives the app your media. Replace the path with your own folder.

Open `http://localhost:8990`, or the server's address with `:8990`.

## Permissions

The container runs as user 1000. The `config` folder must belong to user 1000. To run as another user, add `--user`, for example `--user 1000:1000`.

If the media folder is not readable by user 1000, the app cannot scan it.

## Setup code

When you open the setup page from another device, it asks for a code. Find the code in the log:

```
docker logs videoplus
```

## Next

[First run](../first-run.md).

Not tested yet with this exact command. The command comes from `docs/INSTALL.md`.
