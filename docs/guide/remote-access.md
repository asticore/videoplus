# Remote access

The [README](../../README.md#watch-away-from-home-with-your-own-name) has the three steps: get a name, point it at your server, forward port 443. This page covers the rest.

## Why not a Cloudflare Tunnel

Cloudflare's [service terms](https://www.cloudflare.com/service-specific-terms-application-services/) let it limit Free, Pro and Business accounts that send video through its network. A tunnel and an orange-cloud record do that. A **DNS only** (grey cloud) record only answers where your server is, so the video does not pass through Cloudflare. That is our reading of the terms.

## Updating the address

Video Plus can write the record for Cloudflare and DuckDNS. With **Update it when my internet address changes** ticked, it asks Cloudflare (`1.1.1.1`) for your public address every 5 minutes, and rewrites the record only when the address differs. A problem is shown on the same page.

- It uses your IPv4 address when you have one, and IPv6 only when you do not.
- If the name already has a record of another kind in Cloudflare, such as a tunnel's `CNAME`, Video Plus leaves it alone. Delete it there first.
- A Cloudflare token can change your DNS. Limit it to the one domain.

## Ports and firewalls

- **Docker:** add `-p 8443:8443`. The page may show the container's address, so forward the port to the host's address.
- **Synology:** if the DSM firewall is on, allow port 8443.
- **Linux:** if a firewall is on, allow port 8443, for example `sudo ufw allow 8443/tcp`.
- **Windows:** the installer allows Video Plus on private networks. Set your home network to Private.
- Some routers do not let devices at home use the domain. At home, use `http://your-server:8990`.

## When you cannot forward a port

Behind carrier-grade NAT (CGNAT), or on a network you do not control:

- **Tailscale:** install it on the server, and choose **Tailscale or a reverse proxy** in Video Plus. The page shows the commands.
- **Ask your provider** for a public IPv4 address. Some charge for it.

A name from DuckDNS or Cloudflare alone does not get past CGNAT.

## Other free names

Dynu, FreeDNS and dynv6 give free names. Video Plus cannot write their records, so use their update tool, then enter the name under **My own domain**. deSEC's free `dedyn.io` names were closed to new sign-ups in September 2026.

Check each provider's current terms. Not tested yet: real Cloudflare and DuckDNS accounts, and access over the internet.
