# Install on Linux

Use the `.deb` file on Debian, Ubuntu and Raspberry Pi OS. Use the `.rpm` file on Fedora and similar systems. Download the file from the Releases page.

## Debian, Ubuntu, Raspberry Pi OS

```
sudo apt install ./videoplus.deb
```

The package installs FFmpeg with it.

## Fedora and similar

```
sudo dnf install ./videoplus.rpm
```

FFmpeg is installed too if your system offers it. If it is not, install FFmpeg yourself.

## Requirements

- x64 or arm64 with a glibc system, such as Debian, Ubuntu or Fedora.
- Alpine Linux is not supported.

## The service

The service is called `videoplus`. It runs as a user called `videoplus`. It starts with the computer.

Give that user read access to your media. For example:

```
sudo usermod -aG yourgroup videoplus
sudo systemctl restart videoplus
```

Change the settings in `/etc/default/videoplus`. For example, `VIDEOPLUS_ADDR=:9000` changes the port.

## Next

[First run](../first-run.md).

Not tested yet on any Linux distribution.
