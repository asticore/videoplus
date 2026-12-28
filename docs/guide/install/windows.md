# Install on Windows

1. Download `windows-x64-setup.exe` from the Releases page.
2. Run it.
3. Windows shows a warning because the installer is not signed yet. Choose **More info**, then **Run anyway**.

## What the installer does

- It installs Video Plus as a service. The service starts with the computer.
- It installs FFmpeg.
- It offers to give the service access to your Videos, Music and Pictures folders.
- The service runs under its own limited account, `NT SERVICE\VideoPlus`.

The icon by the clock opens Video Plus.

## Folders the service cannot open

To use another folder, give `NT SERVICE\VideoPlus` access to it:

1. Right-click the folder and choose **Properties**.
2. Open the **Security** tab.
3. Add `NT SERVICE\VideoPlus` and give it read access. Give write access only if you want Video Plus to sort files.

## Next

[First run](../first-run.md).

Not tested yet on Windows 10 or 11.
