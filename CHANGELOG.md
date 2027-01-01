# Changelog

One line per change. Background, measurements and ticket references: release notes in the project's Doc Hub (`releases/<version>.md`).

## [Unreleased]

## [1.7.0] - 2027-01-01

### Added
- Several Zigbee networks on one proxy (`mqtt.zigbee_networks`): each network has a fixed id and is sent as `zigbee2mqtt@<id>/…`, its device list before its values. The heartbeat carries the state per network (`meta.networks`), commands go to the network that reaches the device, the device page shows the network. Without the setting nothing changes. MQTT targets only.
- Heartbeat: `monitor.former_device` names the former device name after a rename (`meta.svc_formerly`).

### Fixed
- MQTT 5 upstream: brokers that acknowledge with a success code other than 0x00 or 0x10 (e.g. 0x01) got the same message again and again and nothing after it. Every code below 0x80 now counts as delivered.

## [1.6.1] - 2027-01-01

### Fixed
- Local broker: retained messages no longer disappear after 24 hours. A client connecting later (e.g. a dashboard or automation) got neither device list nor state of zigbee2mqtt until zigbee2mqtt was restarted.
- Control: with several proxies on one account, a proxy without the device now answers `device unknown to zigbee2mqtt`, no longer `field not allowed` or `device not allowed`.

### Security
- `SECURITY.md`: how to report a vulnerability.

## [1.6.0] - 2026-12-30

### Added
- Devices: the proxy remembers at which intervals each Zigbee device reports and its longest gaps, with their cause (device, proxy not running, zigbee2mqtt offline, several devices silent); shown when a device is opened and as `rhythm`/`own_rhythm` in `/api/v1/devices`. Kept locally, nothing is sent upstream.

### Changed
- Devices: "last seen" uses `last_seen` of zigbee2mqtt if the message carries it, so values repeated at a start no longer count as seen.

## [1.5.2] - 2026-12-29

### Fixed
- The packages crashed at start with `SIGILL` on processors without AVX (e.g. Intel Celeron N5095): the C part of the Go runtime contained AVX instructions. Proxy and bridge are now built without C code; they are static and no longer depend on the glibc version. CI starts them on a simulated processor without AVX.

### Added
- Release archives with proxy and bridge for Linux (x86-64, ARM64), macOS (Intel, Apple Silicon) and Windows, plus `SHA256SUMS`.

### Security
- Go 1.26.12 and `golang.org/x/net` 0.65 (GO-2026-7037, -7049, -7051, -7052).

## [1.5.1] - 2026-12-03

### Fixed
- Crash with MQTT 5 topic aliases (`mqtt.topic_alias`, routes `topic_alias`): with more than 64 different topics in one connection the proxy panicked (`index out of range [65] with length 65` in paho.golang's topic alias extension) and was restarted by systemd. The proxy now assigns aliases itself, at most as many as the broker allows in its CONNACK (`TopicAliasMaximum`); further topics are sent in full.

## [1.5.0] - 2026-12-03

**Upgrade:** commands from the upstream now reach zigbee2mqtt through the proxy, switched on by default. Without configuration the upstream may set the controls (`state`, `brightness`, `color_temp`, `color`, `position`, `state_<channel>`) of every device (a route: of its own devices); `control.enabled: false` turns this off. `mqtt.downstream_config` is ignored (it never worked) and `…/set`, `…/get` and `bridge/request/…` are no longer forwarded upstream. If zigbee2mqtt is attached to another broker (e.g. Mosquitto next to Home Assistant), set `control.broker`.

### Added
- Heartbeat: `svc_bridge_online` (and `svc_bridge_state_age_s`) report the state of the zigbee2mqtt bridge from `<base>/bridge/state`, including its last will — a stopped zigbee2mqtt shows up at once instead of only as silence. Missing until a state has been seen.
- Statistics: messages per second (average, min, max) for received and forwarded messages. Min/max are taken over the 15-second samples and stored per 10-minute slot and per day (`rates` in `/api/v1/history` and `/history/detail`); values before this version have no min/max.
- Return path: commands on `cmd/zb/<…>/<ieee>/set` from the upstream go to `zigbee2mqtt/<device>/set`; the acknowledgement on the same topic with `/ack` reports `ok` only once the device reports the new state, otherwise `timeout` or `rejected` with a reason.
- `control.allow` (routes: `control_allow`): `operate` (default, controls only), `writable` (every field the device reports as settable, including settings and calibration), `list` (only `control.devices` / `routes[].control`). Without `list`, a list only adds fields and never restricts.
- Each route switches only its own `devices`; newly paired devices are switchable without a restart.
- Commands are never buffered or retried: stored (retained) commands are dropped, a command sent while the proxy was offline is never executed late, at most 10 commands per device and minute.
- `control.subscribe` / `routes[].control_subscribe` (default `cmd/zb/#`): no customer number needed on the proxy.
- `/api/v1/control` and a "Remote control" card in the Filters tab: scope per upstream, results since start, last 200 commands.
- `commands_skipped_total` counts commands that were not forwarded upstream.
- Devices table: offline devices are collapsed into one row at the end and can be expanded; the choice is remembered in the browser.

### Changed
- Public docs no longer describe one specific backend: the new page [Advanced use](docs/backend_en.md) documents heartbeat, remote control and return path as general interfaces, with a flow diagram. `docs/mlc-sensor-monitor*.md` and `docs/mlc-sensor-ingest-api.md` were removed.
- A subscription the broker rejects is logged with its reason code (e.g. `0x87` not authorized).
- Dark mode: gradient background instead of a flat surface; cards and header slightly translucent.
- `task install-service` (package installation) stops if the package is not installed instead of replacing a working unit; for running from the repository use `task install-service:local`.

### Removed
- `mqtt.downstream_config` (cloud → local relay); replaced by the return path above.

## [1.4.0] - 2026-11-26

### Added
- Live view: topic filter above the tree — text or MQTT pattern (`+`, `#`); non-matching topics are hidden.

### Fixed
- The dashboard froze: the live tree rebuilt every node, about 118,000 with zigbee2mqtt's bridge topics, on each message, even while hidden.
- After a proxy restart the live view reconnected every 5 s forever instead of asking to sign in again.

## [1.3.0] - 2026-11-25

### Changed
- Web UI: interruptions and filters have their own tabs; interruptions show a summary per reason and the longest one.
- The sign-in form appears in every protected tab (Filters, Live).
- Charts zoom by dragging across them; zooming into the last 31 days loads 10-minute values.
- Chart tooltips are compact: period, colour, name and whole numbers on one line each.

## [1.2.1] - 2026-11-25

### Fixed
- Filter hits counted only as "not allowed" when the topic was also on the ignore list; the ignore list is now checked first.
- Heartbeat keys now match what the Sensor Monitor accepts (`svc_buffer_pending`, `svc_upstream_connected`, … and `meta.svc_version` / `meta.svc_product`); 1.2.0 used names the monitor dropped. An age is left out until the event first happened, instead of -1.

### Changed
- `config.example.yaml` ignores `homeassistant/` (zigbee2mqtt discovery) explicitly.

## [1.2.0] - 2026-11-25

**Upgrade:** statistics are now public by default (`server.public_stats`, `server.public_devices`); the live view, `/config` and `/filters` need `server.password` or a request from `127.0.0.1`. Without a password the web server no longer falls back to `127.0.0.1` unless `public_stats: false`. Rebuild with `task build` — the Taskfile now builds packages instead of single `main.go` files.

### Added
- History per 10 minutes (31 days) and per day (400 days) under `<storage.path>/history/`.
- Interruptions of forwarding recorded to the second: upstream down, paused, buffer full.
- Statistics per Zigbee device: messages, usual interval, last seen, battery, link quality, silent detection.
- New web UI with Statistics and Live tabs, sticky header, day/week/month/year charts.
- Sign-in form with session cookie for the live view; basic auth keeps working.
- API: `/status`, `/history`, `/history/detail`, `/devices`, `/devices/history`, `/filters`, `/login`, `/logout`.
- Topic-filter drops are counted (`messages_filtered_total`, hits per rule).
- Heartbeat sends buffer, upstream and Zigbee connection, last forward age and version.
- Remote control listens in the customer's branch (`monitor.customer_number`).
- Setting `mqtt.zigbee_base_topic` for the device statistics.

### Changed
- Styling with Tailwind (standalone CLI, `task web:css`); Bootstrap removed.
- Charts with ml-time-graph 1.25.0, vendored with checksum (`task web:vendor`).

### Fixed
- The MQTT forwarders reported "connected" while the upstream was unreachable.
- The live tree flickered, showed binary data from merged packets and printed arrays as `[object Object]`.
- A rejected remote-control subscription (SUBACK 0x80) was reported as active.

### Security
- `json_inject` no longer lets a payload backdate the receive time.
- Dependencies updated: Go 1.26.11, gorilla/websocket (GO-2026-6278), x/net, x/crypto, otel, badger, paho.
- Failed sign-ins are slowed to about one per second.

## [1.1.0] - 2026-11-07

**Upgrade:** the local broker now listens on `127.0.0.1` only. If zigbee2mqtt runs on another host, set `mqtt.bind` and an account in `mqtt.local_users` — otherwise the proxy refuses to start. Without `server.username`/`server.password` the dashboard is reachable on `127.0.0.1` only.

### Added
- Routes: additional upstreams, each with its own credentials, buffer, filter and device list.
- Self-monitoring: heartbeat to the MLC Sensor Monitor and remote pause/resume/restart/stop (`monitor.enabled`).
- Downstream routing from the upstream to local clients.
- Settings `mqtt.bind`, `mqtt.local_users`, `mqtt.client_id`, `monitor.max_pause_minutes`.
- Permanently rejected messages are kept in `dead-letter.jsonl` instead of being deleted.
- Counters for dead-lettered and tail-dropped messages in `/api/v1/stats`.
- `--version`; the version now comes from the `VERSION` file.
- systemd units for running from the repository (`deploy/systemd/`).

### Fixed
- Buffer entries could stay stuck until restart, leave out of order, or overwrite each other.
- Tail drop measured the database file instead of the pending buffer.
- 100 % CPU from tombstone scans in the buffer.
- MQTT reason code 0x10 (no subscribers) was treated as rejection and the message deleted.
- One permanently rejected message (MQTT ≥ 0x80, HTTP 400/413) stalled all forwarding.
- Invalid JSON in HTTP mode was dropped silently and counted as forwarded.
- Remote `restart` exited with code 0, so the package unit did not restart.
- A route lost a renamed device; it now follows the IEEE address.
- Packages carried version 1.0.2 regardless of the release.

### Security
- The local broker accepted unauthenticated connections on all interfaces.
- The WebSocket port accepted any origin; `/mqtt` now requires the same origin.
- Dashboard: `Access-Control-Allow-Origin: *` removed, security headers added, stored XSS fixed.
- Retained remote-control commands are ignored; a pause ends after `monitor.max_pause_minutes`.
- All boxes used the same MQTT client IDs and kicked each other off the broker.
- Packages contained the local `config.yaml` with credentials; they now ship the example, mode 0640.
- Messages above 1 MiB are refused; the deduplication list no longer grows without bound.
- 15 reachable vulnerabilities fixed (Go 1.26.10, x/net, quic-go, compress).
- Removed a revoked ingest token from `config.example.yaml`.

## [1.0.2] - 2026-06-07

### Added
- **Disk Full Protection (Tail Drop)**: Monitoring of BadgerDB disk usage. Upon reaching a configurable limit (Default: 1024 MB), the proxy silently drops new messages to reliably prevent OS corruption (e.g. on Raspberry Pi SD cards) from disk exhaustion.
- **Bidirectional MQTT Bridge**: The included CLI helper tool (`bin/mqttbridge`) now supports a `--bidi` flag for bidirectional routing (`Master <-> Slave`) with thread-safe loop detection to prevent echo loops.

## [1.0.0] - 2026-06-07

### Added
- **MQTT 5 Topic Aliases**: Massively reduces payload overhead by replacing long topics with integers (includes automatic upstream restart detection).
- **Smart JSON Deduplication**: Filters redundant sensor data (debouncing) based on the exact payload. Supports optional `ignore_keys` (e.g., `last_seen`, `linkquality`).
- **Poison Message Protection**: Worker automatically stops endless loops if the upstream broker rejects messages due to invalid topics or payloads (`Reason Code != 0` or wildcards in publish topics).
- **Graceful Shutdown**: Safe shutdown of web server routines and BadgerDB upon receiving OS signals (`SIGTERM`/`SIGINT`), actively protecting against database corruption.
- **Dashboard Security**: The diagnostic web server (`:8097`) can now be completely disabled via `server.enable: false` or secured with HTTP Basic Auth (`username` & `password`), including websocket protection.
- **Packaging (DEB/RPM)**: Release builds via nfpm/goreleaser for native Linux installation as a systemd service.

### Changed
- **Worker Refactoring**: Significantly more robust queue processing and cleaner BadgerDB integration.
- **Configuration File**: The `config.yaml` has been expanded with numerous new options (`deduplicate_interval_ms`, `topic_alias`, `server.enable`, `server.username`, etc.).
