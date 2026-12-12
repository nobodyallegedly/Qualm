#!/usr/bin/env bash
# Sets up a fresh Ubuntu 24.04 server to run qualm.money: a pruned Bitcoin
# Core, the Qualm node (qualmd) as a service, and Caddy serving the site over
# HTTPS. It is safe to run again: that is how updates are installed.
#
# Run as root from a clone of the repository:  bash deploy/install.sh
set -euo pipefail

BITCOIN_VERSION="${BITCOIN_VERSION:-32.1}"
DOMAIN="${DOMAIN:-qualm.money}"
SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY="$SRC/deploy"

say() { printf '\n== %s\n' "$*"; }
die() { printf '\nERROR: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || die "run this as root (or with sudo)"
[ -r /etc/os-release ] && . /etc/os-release
[ "${ID:-}" = ubuntu ] || [ "${ID:-}" = debian ] || die "this needs Ubuntu 24.04 (or Debian 12 or later)"

case "$(uname -m)" in
  x86_64)  BTC_ARCH=x86_64-linux-gnu;  GO_ARCH=amd64 ;;
  aarch64) BTC_ARCH=aarch64-linux-gnu; GO_ARCH=arm64 ;;
  *) die "unsupported processor: $(uname -m)" ;;
esac

mem_mb=$(awk '/MemTotal/ {print int($2/1024)}' /proc/meminfo)
disk_gb=$(df -BG --output=size / | tail -1 | tr -dc 0-9)

say "Packages"
export DEBIAN_FRONTEND=noninteractive
apt-get update -q
apt-get install -y -q ca-certificates curl git gnupg jq python3 ufw caddy unattended-upgrades >/dev/null

say "Swap"
if [ "$(swapon --show | wc -l)" -eq 0 ] && [ "$mem_mb" -lt 7000 ]; then
  fallocate -l 2G /swapfile && chmod 600 /swapfile && mkswap -q /swapfile && swapon /swapfile
  grep -q '^/swapfile' /etc/fstab || echo '/swapfile none swap sw 0 0' >> /etc/fstab
  echo "added 2 GB of swap"
else
  echo "not needed"
fi

say "Users and folders"
id bitcoin >/dev/null 2>&1 || useradd --system --home /var/lib/bitcoind --shell /usr/sbin/nologin bitcoin
id qualm   >/dev/null 2>&1 || useradd --system --home /var/lib/qualm --shell /usr/sbin/nologin qualm
install -d -o bitcoin -g bitcoin -m 0750 /var/lib/bitcoind
install -d -o qualm -g qualm -m 0700 /var/lib/qualm
install -d -m 0755 /etc/bitcoin /var/www/qualm
install -d -o root -g qualm -m 0750 /etc/qualm

say "Bitcoin Core $BITCOIN_VERSION"
if [ "$(/usr/local/bin/bitcoind -version 2>/dev/null | head -1 | grep -o 'v[0-9.]*' || true)" != "v$BITCOIN_VERSION" ]; then
  tmp=$(mktemp -d)
  base="https://bitcoincore.org/bin/bitcoin-core-$BITCOIN_VERSION"
  tarball="bitcoin-$BITCOIN_VERSION-$BTC_ARCH.tar.gz"
  curl -fsSL -o "$tmp/$tarball" "$base/$tarball"
  curl -fsSL -o "$tmp/SHA256SUMS" "$base/SHA256SUMS"
  curl -fsSL -o "$tmp/SHA256SUMS.asc" "$base/SHA256SUMS.asc"
  (cd "$tmp" && sha256sum --ignore-missing --check SHA256SUMS | grep -q "$tarball: OK") || die "Bitcoin Core download does not match its checksum"
  # The checksums must be signed by several of Bitcoin Core's builders.
  git clone -q --depth 1 https://github.com/bitcoin-core/guix.sigs "$tmp/guix.sigs"
  export GNUPGHOME="$tmp/gnupg"; install -d -m 700 "$GNUPGHOME"
  gpg -q --import "$tmp"/guix.sigs/builder-keys/*.gpg 2>/dev/null || true
  good=$(gpg --status-fd 1 --verify "$tmp/SHA256SUMS.asc" "$tmp/SHA256SUMS" 2>/dev/null | grep -c '^\[GNUPG:\] GOODSIG' || true)
  unset GNUPGHOME
  [ "$good" -ge 3 ] || die "Bitcoin Core checksums carry only $good good builder signatures (need 3)"
  echo "checksum verified, signed by $good builders"
  tar -xzf "$tmp/$tarball" -C "$tmp"
  install -m 0755 "$tmp/bitcoin-$BITCOIN_VERSION/bin/bitcoind" "$tmp/bitcoin-$BITCOIN_VERSION/bin/bitcoin-cli" /usr/local/bin/
  rm -rf "$tmp"
else
  echo "already installed"
fi

say "Bitcoin Core settings"
# The node reads each Bitcoin block once, when it is 100 deep, and at first
# start the 2,016 blocks before the anchor; pruning keeps more than enough.
if [ "$disk_gb" -ge 70 ]; then prune=20000; else prune=10000; fi
dbcache=$(( mem_mb * 3 / 10 )); [ "$dbcache" -gt 4000 ] && dbcache=4000; [ "$dbcache" -lt 450 ] && dbcache=450
if [ ! -s /etc/qualm/qualmd.env ]; then
  rpcpass=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
  printf 'QUALM_BITCOIND_PASS=%s\n' "$rpcpass" > /etc/qualm/qualmd.env
fi
chown root:qualm /etc/qualm/qualmd.env; chmod 0640 /etc/qualm/qualmd.env
rpcpass=$(sed -n 's/^QUALM_BITCOIND_PASS=//p' /etc/qualm/qualmd.env)
rpcauth=$(RPCPASS="$rpcpass" python3 -c '
import hmac, os, secrets
salt = secrets.token_hex(16)
print("qualm:" + salt + "$" + hmac.new(salt.encode(), os.environ["RPCPASS"].encode(), "sha256").hexdigest())')
cat > /etc/bitcoin/bitcoin.conf <<EOF
# Written by Qualm's deploy/install.sh; rerunning it rewrites this file.
server=1
prune=$prune
dbcache=$dbcache
# Qualm reads blocks only: no wallet, no mempool relay, no inbound peers.
disablewallet=1
blocksonly=1
listen=0
maxconnections=16
rpcbind=127.0.0.1
rpcallowip=127.0.0.1
rpcauth=$rpcauth
# Log to the journal (see: journalctl -u bitcoind), not to a growing file.
printtoconsole=1
nodebuglogfile=1
EOF
chmod 0644 /etc/bitcoin/bitcoin.conf
echo "prune=$prune MB, dbcache=$dbcache MB"

say "Go (to build the node)"
go_version=$(awk '/^go /{print $2}' "$SRC/go.mod")
if [ "$(/usr/local/go/bin/go env GOVERSION 2>/dev/null || true)" != "go$go_version" ]; then
  file="go$go_version.linux-$GO_ARCH.tar.gz"
  sum=$(curl -fsSL 'https://go.dev/dl/?mode=json&include=all' | jq -r --arg f "$file" '.[].files[] | select(.filename==$f) | .sha256')
  [ -n "$sum" ] || die "no checksum published for $file"
  curl -fsSL -o "/tmp/$file" "https://go.dev/dl/$file"
  echo "$sum  /tmp/$file" | sha256sum --check --quiet || die "Go download does not match its checksum"
  rm -rf /usr/local/go && tar -C /usr/local -xzf "/tmp/$file" && rm "/tmp/$file"
fi
export PATH=/usr/local/go/bin:$PATH GOCACHE=/var/cache/qualm-build GOPATH=/var/cache/qualm-gopath GOFLAGS=-trimpath

say "Building qualmd and qlm"
(cd "$SRC" && go build -o /usr/local/bin/qualmd ./cmd/qualmd && go build -o /usr/local/bin/qlm ./cmd/qlm)
for f in qualm-status qualm-launch qualm-update; do install -m 0755 "$DEPLOY/bin/$f" /usr/local/bin/; done

say "Building the site"
rm -rf /var/www/qualm/soon.new && cp -r "$DEPLOY/soon" /var/www/qualm/soon.new
rm -rf /var/www/qualm/soon && mv /var/www/qualm/soon.new /var/www/qualm/soon
if [ -d "$SRC/web" ]; then
  rm -rf /var/www/qualm/live.new && cp -r "$SRC/web/site" /var/www/qualm/live.new
  (cd "$SRC" && GOOS=js GOARCH=wasm go build -o /var/www/qualm/live.new/qualm.wasm ./web/wasm)
  cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" /var/www/qualm/live.new/
  rm -rf /var/www/qualm/live && mv /var/www/qualm/live.new /var/www/qualm/live
fi
# Before launch the domain shows a blank page; qualm-launch points it at the site.
[ -L /var/www/qualm/current ] || ln -sfn soon /var/www/qualm/current

say "Validator key"
if [ ! -s /etc/qualm/validator.key ]; then
  /usr/local/bin/qlm keygen -o /etc/qualm/validator.key >/dev/null
fi
chown qualm:qualm /etc/qualm/validator.key; chmod 0600 /etc/qualm/validator.key
echo "validator address: $(/usr/local/bin/qlm address -key /etc/qualm/validator.key)"

say "Services"
install -m 0644 "$DEPLOY/systemd/bitcoind.service" "$DEPLOY/systemd/qualmd.service" /etc/systemd/system/
install -d /etc/systemd/journald.conf.d
install -m 0644 "$DEPLOY/journald.conf" /etc/systemd/journald.conf.d/qualm.conf
systemctl restart systemd-journald
sed "s/qualm\.money/$DOMAIN/g" "$DEPLOY/Caddyfile" > /etc/caddy/Caddyfile
systemctl daemon-reload
systemctl enable -q bitcoind caddy
systemctl restart bitcoind   # rereads bitcoin.conf; safe at any time
systemctl reload-or-restart caddy
if [ -f /etc/qualm/genesis.json ]; then
  systemctl enable -q qualmd && systemctl restart qualmd
fi

say "Firewall"
ufw allow OpenSSH >/dev/null
ufw allow 80/tcp >/dev/null
ufw allow 443/tcp >/dev/null
ufw --force enable >/dev/null
ufw status | head -1

say "Automatic security updates"
systemctl enable -q --now unattended-upgrades
echo on

say "Done"
cat <<EOF
Bitcoin is now downloading and checking its history. That takes a day or two.
Check on it at any time with:   qualm-status
Launch day (not before):        qualm-launch
EOF
