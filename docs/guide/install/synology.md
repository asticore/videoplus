# Install on Synology

Synology runs DSM 7.

**Not tested yet on a real Synology.** Treat these steps as a plan. The package is built, but nobody has installed it on a NAS yet.

## 1. Install the package

1. Download the `.spk` file. Pick the one for your processor:
   - **x64** for Intel and AMD models.
   - **arm64** for models with a Realtek or Marvell processor.
2. In **Package Center**, choose **Manual Install**, and pick the `.spk`.
3. DSM warns that the package is not from Synology. This is expected.

FFmpeg, which plays and converts your files, is inside the package. There is nothing else to install.

If you also have an FFmpeg package from SynoCommunity installed, Video Plus uses that one instead.

## 2. Choose your media folders

The installer asks for the shared folders that hold your movies and TV, your music and your photos. It starts with `video`, `music` and `photo`. Type the names your NAS uses. A folder that does not exist is created.

Video Plus gets read and write access to those folders. You do not need to set any permissions for them.

## Give access to another folder

Video Plus runs as a user called `videoplus`. DSM does not let a package open folders it was not given, so add any other folder yourself:

1. In **Control Panel**, open **Shared Folder**.
2. Edit the folder.
3. Under **Permissions**, choose **System internal user** from the list at the top.
4. Give `videoplus` read and write access, or read access if it should never move or rename files. Save.

If a folder inside a shared folder still cannot be opened, right-click it in **File Station**, choose **Properties**, **Permission**, give `videoplus` the same access, and apply it to the folder, its subfolders and files.

## 3. Open it

Open `http://your-nas:8990`, or use the Video Plus link in the DSM desktop.

Then follow [First run](../first-run.md).
