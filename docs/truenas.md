# Deploying on TrueNAS SCALE

This guide covers running `apt-cacher-ultra` as a hardened **Custom App** on TrueNAS SCALE (Docker Compose) as a drop-in replacement for `apt-cacher-ng` on port `3142`.

---

## 1. Prepare Storage & Permissions

The container runs as non-root UID/GID **`10001:10001`** (`acu:acu`). Create a dataset (for example, `tank/cache/apt-cacher-ultra`) and set ownership so the container can write its cache and SQLite database:

```bash
mkdir -p /mnt/<pool>/cache/apt-cacher-ultra/data
mkdir -p /mnt/<pool>/cache/apt-cacher-ultra/config
chown -R 10001:10001 /mnt/<pool>/cache/apt-cacher-ultra/data
```

> **ZFS Tip:** On the cache dataset, setting `atime=off` and `compression=lz4` (or `zstd`) reduces metadata write amplification and saves space on package lists.

---

## 2. Create `config.toml`

Create `/mnt/<pool>/cache/apt-cacher-ultra/config/config.toml` (readable by UID `10001`, e.g., `chmod 644`):

```toml
[cache]
dir = "/var/cache/apt-cacher-ultra"
listen = "0.0.0.0:3142"
# Hostname or LAN IP clients use to reach this TrueNAS host
advertise_host = "<truenas-host>:3142"

[upstream]
allowed_host_regex = ['^.*$']
# Block internal/private destinations after DNS resolution (SSRF protection)
deny_target_ranges = [
  "0.0.0.0/8", "127.0.0.0/8", "::/128", "::1/128",
  "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7",
  "169.254.0.0/16", "fe80::/10", "100.64.0.0/10",
]
allow_https_to_http_redirect = false

[adoption]
# Set to true after reading docs/configuration.md if you want atomic snapshot adoption
enabled = false

[admin]
# Bind to 127.0.0.1:6789 to keep the Admin UI/metrics container-local,
# or 0.0.0.0:6789 on a trusted LAN if you publish port 6789.
listen = "127.0.0.1:6789"

[log]
format = "json"

[tls_mitm]
enabled = false
```

---

## 3. Deploy as a TrueNAS Custom App

In the TrueNAS SCALE Web UI:
1. Go to **Apps → Discover Apps → Custom App** (or **Install via YAML**).
2. Paste the following Compose YAML, replacing `<pool>` with your ZFS pool name:

```yaml
services:
  apt-cacher-ultra:
    image: ehlers320/apt-cacher-ultra:latest
    container_name: apt-cacher-ultra
    restart: unless-stopped
    ports:
      - "3142:3142"
      # Uncomment only if admin.listen is 0.0.0.0:6789 on a trusted LAN:
      # - "6789:6789"
    volumes:
      - /mnt/<pool>/cache/apt-cacher-ultra/data:/var/cache/apt-cacher-ultra
      - /mnt/<pool>/cache/apt-cacher-ultra/config/config.toml:/etc/apt-cacher-ultra/config.toml:ro
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    stop_grace_period: 60s
```

> **Note:** `stop_grace_period: 60s` gives SQLite enough time to checkpoint and shut down cleanly during app restarts or TrueNAS upgrades.

---

## 4. Point APT Clients to TrueNAS

On each Debian, Ubuntu, or Proxmox host/LXC, configure APT to use the proxy in `/etc/apt/apt.conf.d/00apt_cache`:

```text
Acquire::HTTP::Proxy "http://<truenas-host>:3142";
```

*(If you are migrating from `apt-cacher-ng` on port `3142`, existing client configs work without changes.)*

---

## 5. Verify

Check container health from the TrueNAS shell:

```bash
docker exec apt-cacher-ultra wget -qO- http://127.0.0.1:6789/healthz
```

Then test from a client:

```bash
sudo apt-get update
```

---

## 6. Optional: Push Metrics via OpenTelemetry (OTLP/gRPC)

Instead of (or in addition to) exposing `/metrics` on port `6789`, `apt-cacher-ultra` can push all `acu_*` and process metrics directly to an OpenTelemetry Collector over OTLP/gRPC. Add an `[otel]` block to `config.toml`:

```toml
[otel]
enabled = true
endpoint = "<otlp-collector-host>:4317"
insecure = true
interval = "60s"
service_name = "apt-cacher-ultra"
```

When `[otel]` is enabled, you do not need to publish port `6789` in Compose unless you also want to access the Admin UI.
