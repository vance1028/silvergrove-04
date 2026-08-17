# freightcoord — 货代截关舱位协调服务

A self-contained Go backend that coordinates the four interlocking freight-forwarding
processes before each voyage's cargo cutoff (截关前72小时): space booking, thermal-goods
reefer declaration, port-gate appointments, and destination-port clearance.

## Business scope

The freight supervisor unifies slot coordination 72h before each sailing. Participants
include the carrier (Haijie Shipping), energy-storage & power-battery cargo owners,
Ningbo/Yiwu truck dispatch, the Chuanshan yard, and Rotterdam/Hamburg destination agents.

| Process | Rule |
|---|---|
| Space booking | Cargo owner submits a guarantee ≥6 days before departure to lock a space number |
| Allocation | Carrier allocates remaining capacity by descending cargo value |
| Reefer declaration | Yard keeps only one container per plug-in slot for simultaneous arrivals |
| Gate appointment | Trucks enter within a two-hour window |
| Release | Only the carrier release desk may release a locked space |
| Concurrent amendment | 1h before cutoff, amendments process serially by space number with diff receipts |
| Rollover recovery | On roll-over or port-skip, cargo is re-hung to the next voyage or rerouted to the Suez line and destination agents are notified to reschedule clearance |
| Audit | Every state change is recorded for reconciliation |

## Quick start

```bash
go run ./cmd/server
```

The server listens on `:52958`. State is persisted to `/tmp/freightcoord-state.json`
(override with `FREIGHT_DATA_PATH`).

## Docker

```bash
docker build -t freightcoord .
docker run -p 52958:52958 freightcoord
```

Supports `linux/amd64` and `linux/arm64`:
```bash
docker buildx build --platform linux/amd64,linux/arm64 -t freightcoord .
```

## Configuration (environment variables)

| Variable | Default | Description |
|---|---|---|
| `FREIGHT_ADDR` | `:52958` | Listen address |
| `FREIGHT_DATA_PATH` | `/tmp/freightcoord-state.json` | State snapshot file |

## HTTP API

All request/response bodies are JSON. Set `X-Actor` and `X-Actor-Role` headers
to identify the caller.

| Method | Path | Description |
|---|---|---|
| GET | `/healthz` | Health check |
| POST | `/api/voyages` | Create a voyage |
| GET | `/api/voyages` | List voyages |
| GET | `/api/voyages/{id}` | Get a voyage |
| POST | `/api/bookings` | Create a booking |
| POST | `/api/bookings/{id}/guarantee` | Submit guarantee → lock space |
| POST | `/api/voyages/{id}/allocate` | Allocate spaces by cargo value |
| POST | `/api/bookings/{id}/release` | Release space (carrier release desk only) |
| POST | `/api/voyages/{id}/amend` | Batch amend (serial by space number) |
| POST | `/api/slots` | Create a reefer plug-in slot |
| POST | `/api/reefers/declare` | Declare reefer → reserve slot |
| POST | `/api/gates/appointments` | Book a two-hour gate window |
| POST | `/api/bookings/{id}/notify` | Notify destination agent |
| POST | `/api/voyages/{id}/rollover` | Trigger rollover / port-skip recovery |
| GET | `/api/voyages/{id}/audit` | Audit trail for a voyage |

### Example: create voyage + lock space + allocate

```bash
curl -s localhost:52958/api/voyages -d '{
  "id":"V1","vessel_name":"Haijie Express","carrier":"HAIJIE_SHIPPING",
  "route":"direct","departure_at":"2026-09-01T00:00:00Z","capacity":3
}'

curl -s localhost:52958/api/bookings -d '{
  "id":"B1","voyage_id":"V1","cargo_owner":"OwnerA",
  "cargo_type":"energy_storage_cabinet","cargo_value":5000,
  "container_count":1,"dest_port":"NLRTM"
}'

curl -s localhost:52958/api/bookings/B1/guarantee -d '{"guarantee_ref":"G1"}'
curl -s localhost:52958/api/voyages/V1/allocate -H 'X-Actor-Role: carrier_release_desk'
```

## Project layout

```
cmd/server/            HTTP entry point + graceful shutdown
internal/domain/       Voyage, Booking, Reefer, Gate, Clearance entities + state machines
internal/store/        File-backed concurrent repository
internal/service/     Coordinator: allocation, serial amendment, rollover recovery
internal/transport/http/  Handlers + middleware (logging, recovery)
internal/worker/       Background rollover processor with retry/backoff
```

## Testing

```bash
go test -timeout=120s -count=1 ./...
```

With the race detector:

```bash
go test -race -count=1 ./...
```

Tests cover normal paths, error paths, state transitions, concurrent amendment
(race-safe), idempotency, slot conflicts, rollover reroute, and worker retry/recovery.
