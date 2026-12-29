# Video Plus

One lightweight app for your movies, TV and, as it grows, the rest of your media. You run it on your own computer or NAS.

**Status:** early development. It scans movie and TV folders and plays them in the browser, with accounts for other people. See the [task list](TASKS.md).

## Install on Synology (DSM 7)

1. Download the `.spk` from [Releases](https://github.com/asticore/videoplus/releases): x64 for Intel and AMD models, arm64 for Realtek and Marvell. In **Package Center**, choose **Manual Install** and pick it.
2. The installer asks for your movie, music and photo shared folders, and gives Video Plus read and write access to them. A name that does not exist is created.
3. Open `http://your-nas:8990`. FFmpeg is inside the package, so there is nothing else to install.

For any other folder, open **Control Panel**, **Shared Folder**, edit it, and under **Permissions** choose **System internal user** and give `videoplus` access. More in [Install on Synology](docs/guide/install/synology.md).

## More

- [Install on other systems](docs/INSTALL.md)
- [How it is built](docs/ARCHITECTURE.md)
- [Decisions](docs/DECISIONS.md)
- [Research](docs/RESEARCH.md)
