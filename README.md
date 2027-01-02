# Video Plus

One lightweight app for your movies, TV and, as it grows, the rest of your media. You run it on your own computer or NAS.

**Status:** early development. It scans movie and TV folders and plays them in the browser, with accounts for other people. See the [task list](TASKS.md).

## Install on Synology (DSM 7)

1. Download the `.spk` from [Releases](https://github.com/asticore/videoplus/releases): x64 for Intel and AMD models, arm64 for Realtek and Marvell. In **Package Center**, choose **Manual Install** and pick it.
2. The installer asks for your movie, music and photo shared folders, and gives Video Plus read and write access to them. A name that does not exist is created.
3. Open `http://your-nas:8990`. FFmpeg is inside the package, so there is nothing else to install.

For any other folder, open **Control Panel**, **Shared Folder**, edit it, and under **Permissions** choose **System internal user** and give `videoplus` access. More in [Install on Synology](docs/guide/install/synology.md).

## Install on Windows, Linux or Docker

Download from [Releases](https://github.com/asticore/videoplus/releases).

- **Windows 10 or later:** run `windows-x64-setup.exe`. It is not signed yet, so choose **More info**, then **Run anyway**.
- **Debian, Ubuntu, Raspberry Pi OS:** `sudo apt install ./file.deb`. **Fedora:** `sudo dnf install ./file.rpm`.
- **Docker and other NAS brands:**
  ```
  docker run -d --name videoplus -p 8990:8990 -p 8443:8443 -v ./config:/config -v /path/to/media:/media ghcr.io/asticore/videoplus
  ```

Then open `http://localhost:8990`, or your server's address with `:8990`. The first page creates your account. Details for each system are in the [install guide](docs/guide/install/README.md).

## Watch away from home with your own name

You need a name that points to your home, and one forwarded port on your router. No tunnel is used, so video goes straight from your server to you.

**1. Get a name.**

| Where | Cost | Video Plus updates it when your address changes |
|---|---|---|
| [DuckDNS](https://www.duckdns.org) (`yourname.duckdns.org`) | free | yes |
| [Cloudflare Registrar](https://www.cloudflare.com/domains/) (your own `.com` and others) | yearly fee, at cost price | yes |
| [Dynu](https://www.dynu.com), [FreeDNS](https://freedns.afraid.org), [dynv6](https://dynv6.com) | free | no, use their own update tool |
| [No-IP](https://www.noip.com) | free, confirm every 30 days | no, use their own update tool |

**2. Point it at your server.** In Video Plus, open **Settings**, **Domain and access**, choose **My own domain**, and open **Point the name here automatically**.

- **DuckDNS:** sign in, add a name, and copy the token at the top of their page. Paste the name and token.
- **Cloudflare:** [create an API token](https://dash.cloudflare.com/profile/api-tokens) with the **Edit zone DNS** template, limited to your domain. Enter a name such as `media.yourdomain.com` and paste the token. Video Plus writes a **DNS only** (grey cloud) record. Leave it grey.

Keep **Update it when my internet address changes** ticked. Video Plus then checks every 5 minutes and rewrites the record itself. There is no script to install.

**3. Forward the port.** On your router, forward outside port **443** (TCP) to your server, port **8443**. Then choose **Save and test**. Video Plus gets a free certificate and renews it.

**If your provider uses carrier-grade NAT (CGNAT), this does not work.** Nothing can reach your home from outside, whatever the name says. This is common on mobile, 5G home and some fibre plans. To check, compare the internet (WAN) address on your router's status page with the one shown by a "what is my IP" site. If they differ, or the router's starts with `100.64` to `100.127`, ask your provider for a public address, or use [Tailscale](docs/guide/remote-access.md#when-you-cannot-forward-a-port).

More in [Remote access](docs/guide/remote-access.md).

## More

- [Install on other systems](docs/INSTALL.md)
- [How it is built](docs/ARCHITECTURE.md)
- [Decisions](docs/DECISIONS.md)
- [Research](docs/RESEARCH.md)
