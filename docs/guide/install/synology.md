# Install on Synology

Synology runs DSM 7.

**Not tested yet on a real Synology.** Treat these steps as a plan. The package is built, but nobody has installed it on a NAS yet.

## 1. Install the package

1. Download the `.spk` file. Pick the one for your processor:
   - **x64** for Intel and AMD models.
   - **arm64** for models with a Realtek or Marvell processor.
2. In **Package Center**, choose **Manual Install**, and pick the `.spk`.
3. DSM warns that the package is not from Synology. This is expected.

FFmpeg is not in the package. Install it from the SynoCommunity package source, as the installer page says.

## 2. Give the package access to your media

Video Plus runs as a user called `videoplus`. It needs access to your shared folders.

1. In **Control Panel**, open **Shared Folder**.
2. Edit each folder that holds media.
3. Under **Permissions**, choose **System internal user**.
4. Give `videoplus` read access. Give read and write access only if you want Video Plus to sort files.

## 3. Open it

Open `http://your-nas:8990`, or use the Video Plus link in the DSM desktop.

Then follow [First run](../first-run.md).
