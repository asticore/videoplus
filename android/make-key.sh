#!/usr/bin/env bash
# Makes the key that signs releases of the Android app and saves it as repository secrets.
# Run it once, on your own computer, signed in to the GitHub CLI (gh).
# Keep the file it makes: Android refuses updates signed with a different key.
set -euo pipefail
repo=asticore/videoplus
out="$HOME/videoplus-android-key"
[ -e "$out" ] && { echo "$out already exists. Delete it only if no release was ever signed with it."; exit 1; }
gh auth status >/dev/null || { echo "Run: gh auth login"; exit 1; }
umask 077
mkdir "$out"
password=$(openssl rand -hex 24)
echo "$password" >"$out/password.txt"
openssl req -x509 -newkey rsa:4096 -sha256 -days 18250 -nodes -subj "/CN=Video Plus" -keyout "$out/key.pem" -out "$out/cert.pem" 2>/dev/null
openssl pkcs12 -export -name videoplus -inkey "$out/key.pem" -in "$out/cert.pem" -passout "file:$out/password.txt" -out "$out/videoplus.p12"
rm "$out/key.pem" "$out/cert.pem"
base64 <"$out/videoplus.p12" | gh secret set ANDROID_KEYSTORE_BASE64 --repo "$repo"
gh secret set ANDROID_KEYSTORE_PASSWORD --repo "$repo" <"$out/password.txt"
echo "Done. Back up the folder $out somewhere safe."
