# Running qualm.money

This folder sets up one small server that runs everything: a pruned Bitcoin
node, the Qualm node (`qualmd`), and the website at https://qualm.money with
its HTTPS certificate. You run one command on a fresh server, wait a day or
two for Bitcoin to catch up, and run one more on launch day.

## 1. Rent a server

Any provider will do. It needs:

* 2 or more CPUs, 4 GB or more of memory, 40 GB or more of disk (80 GB is
  more comfortable)
* Ubuntu 24.04
* IPv4 and IPv6 addresses

Hetzner's CX33 (4 CPUs, 8 GB, 80 GB) or CX23 (2 CPUs, 4 GB, 40 GB) are good
choices. Add an SSH key if you have one; if not, the provider emails a root
password.

## 2. Point the domain at it

At your domain registrar, in the DNS settings for qualm.money:

| Type | Name | Value |
|---|---|---|
| A | `@` | the server's IPv4 address |
| AAAA | `@` | the server's IPv6 address (on Hetzner, the range shown with `1` at the end: `2a01:…::1`) |
| CNAME | `www` | `qualm.money` |

Delete any parking or forwarding records for `@` or `www`.

## 3. Run the installer

Open a terminal (on a Mac: the Terminal app) and log in:

```sh
ssh root@YOUR.SERVER.IP
```

Then paste this whole line and press Enter:

```sh
bash -c 'k=/root/.ssh/qualm_deploy; mkdir -p /root/.ssh; [ -f $k ] || ssh-keygen -q -t ed25519 -N "" -C qualm.money -f $k; echo; echo "Add this line as a deploy key at https://github.com/nobodyallegedly/Qualm/settings/keys (leave write access off):"; echo; cat $k.pub; echo; echo "Waiting for GitHub..."; export GIT_SSH_COMMAND="ssh -i $k -o StrictHostKeyChecking=accept-new"; until git clone -q -c core.sshCommand="$GIT_SSH_COMMAND" git@github.com:nobodyallegedly/Qualm.git /opt/qualm-src 2>/dev/null; do sleep 10; done; bash /opt/qualm-src/deploy/install.sh'
```

It prints a line starting with `ssh-ed25519`. The repository is private, so
the server needs this key to read it:

1. Open https://github.com/nobodyallegedly/Qualm/settings/keys
2. Click **Add deploy key**
3. Title: `qualm.money server`. Key: paste the `ssh-ed25519 …` line.
   Leave **Allow write access** unticked.
4. Click **Add key**

Within ten seconds the server notices and installs everything. That takes
about ten minutes. When it says **Done**, Bitcoin has started catching up.

## 4. Wait for Bitcoin

Log in at any time and type:

```sh
qualm-status
```

It says how far Bitcoin has got, whether Qualm is running, whether the site
answers, and how full the disk is. Catching up takes a day or two. Until
launch, https://qualm.money shows a blank page.

## 5. Launch

On launch day, when `qualm-status` says Bitcoin is in sync:

```sh
qualm-launch
```

That anchors Qualm to a Bitcoin block from about an hour ago (six
confirmations, so it cannot be undone), starts the node and puts the
site up. Only fees paid in Bitcoin blocks after that anchor can ever be
claimed. Run it once.

### After launch: give the validator a stake (optional)

Until someone stakes, the server's validator produces every block with the
genesis key alone. It is sturdier for it to hold stake of its own, which
takes one Bitcoin fee. On the server:

```sh
qlm opreturn $(qlm address -key /etc/qualm/validator.key)
```

Add the printed output to any Bitcoin transaction you send. About 17 hours
after it confirms, the fee has been minted to the validator. Then:

```sh
qlm stake -key /etc/qualm/validator.key -amount <most of its balance>
```

The node registers its stake by itself.

## Later

* **Updates:** `qualm-update` fetches the latest code and reinstalls it.
* **Logs:** `journalctl -u qualmd -f` (the node), `journalctl -u bitcoind -f`,
  `journalctl -u caddy -f` (the website). Logs are capped at 1 GB and three
  months.
* **Restarts:** every service restarts by itself after a crash or a reboot.
  To restart one by hand: `systemctl restart qualmd`.
* **Security updates** install themselves every day.
* **The validator key** is `/etc/qualm/validator.key`. It is the only thing
  on the server that cannot be recreated. To keep a copy, run
  `cat /etc/qualm/validator.key` and store the line somewhere private.

## What is where

| | |
|---|---|
| `/opt/qualm-src` | This repository |
| `/etc/bitcoin/bitcoin.conf` | Bitcoin settings: pruned to 10–20 GB of blocks, no wallet, blocks only, RPC on localhost |
| `/var/lib/bitcoind` | Bitcoin's data |
| `/etc/qualm/` | Genesis file (after launch), validator key, bitcoind RPC password |
| `/var/lib/qualm` | Qualm's chain |
| `/var/www/qualm/` | The site (`current` points at `soon` before launch, `live` after) |
| `/etc/caddy/Caddyfile` | The web server: the site, `/v1/` proxied to the node, HTTPS |

Only ports 22 (SSH), 80 and 443 are open. The node's API listens on
127.0.0.1:7368 and is public only through `https://qualm.money/v1/`. The
node-to-node endpoints (`/p2p/`) are not exposed while there is one
validator.
