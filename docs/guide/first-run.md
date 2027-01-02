# First run

The first time you open Video Plus, it sets itself up. The setup has four steps.

## Before you start

Open `http://localhost:8990`, or your server's address with `:8990`. From another device, the page may ask for a setup code. Find it in the log. On Docker, run `docker logs videoplus`.

## Step 1: Create your account

You can:

- **Create your account.** Enter a name and a password of at least 8 characters. This account is the admin.
- **Add this computer to someone's server.** Use this on a computer that joins another Video Plus. Paste the join link from the main server's **Settings**, then **Computers**. See [Libraries and folders](libraries-and-folders.md#folders-on-other-computers).
- **Restore a backup.** Choose a `.zip` backup file. Backups come from Video Plus.

## Step 2: Choose what you will use it for

Pick what you plan to use Video Plus for.

## Step 3: Add your first library

Enter a name, choose a kind, and add a folder. Skip this step if you want to add libraries later. See [Libraries and folders](libraries-and-folders.md).

## Step 4: Play

The last step ends setup. Your library starts to fill as it scans.

## Signing in later

Open Video Plus and enter your email address and password. An account made before email sign-in can use its name until it adds an address under Settings, Account. If you turned on two-step sign-in, enter the code from your authenticator app, or a recovery code.

## Email

After setup, open Settings, People, and fill in Email server. New people then get a link to confirm their address before they can sign in, and people get an email when their account is added to another server. Without an email server, addresses are not confirmed.

## Next

- [Libraries and folders](libraries-and-folders.md)
- If you are moving from another app: [From Plex](from-plex.md) or [From Sonarr and Radarr](from-sonarr-radarr.md)

Not tested yet on a real first run. These steps come from the setup screens in the code.
