# Runtime Idle Lifecycle v1

**Status:** Design contract for the first shared-runtime deployment  
**Depends on:** runtime session leases and runtime ownership lease/epoch fencing  
**Scope:** InRealm world-instance activation, draining and sleep; not SL login presence

## 1. Decision

A world instance is not a dedicated process per user. Published Scene Packages remain immutable assets; a world instance is activated on demand and runs on shared Runtime Worker capacity. A sleeping instance retains durable state in PostgreSQL and immutable package assets in the delivery store, but consumes no continuously scheduled simulation work.

Presence is determined by an authenticated InRealm world session, not by Second Life login state, keyboard/mouse activity, or the existence of a Viewer process.

## 2. Existing baseline (do not duplicate)

The current backend already implements:
- POST /api/v1/worlds/{worldID}/enter and explicit POST /api/v1/sessions/{sessionID}/leave.
- A single-use, short-lived WebSocket ticket bound to the authenticated user, session and instance.
- A 90-second persisted world-session lease, renewed by the authenticated WebSocket session.heartbeat path.
- A 90-second transient cross-node presence lease for remote PresenceHub members.
- Reconnect/resume and checkpoint APIs documented in the Viewer integration contract.
- Runtime ownership lease primitives with owner + epoch fencing on the dedicated runtime-ownership branch.

The 90-second remote PresenceHub lease is a cross-node transient-presence cleanup mechanism. It is not a substitute for the persisted world_sessions.lease_expires_at authority and must not directly decide whether an instance may sleep.

## 3. Presence authority

A session counts as present for an instance only when all of these database conditions hold:
- world_sessions.instance_id = instance.id;
- status IN ('active', 'suspended') (suspended sessions count during the documented reconnect grace);
- lease_expires_at > now().

A local WebSocket connection or a transient NOTIFY event alone is never sufficient to keep an instance awake. Conversely, lack of keyboard/mouse/avatar movement is not evidence that a user left: an idle user may be listening to music, watching others, or simply remaining in the room.

An orderly leave marks the session left immediately. An ungraceful disconnect is detected by persisted lease expiry. Do not shorten the existing 90-second session lease solely to make sleeping faster; that lease also protects reconnect/resume.

## 4. Instance lifecycle

The lifecycle controller operates on the existing instance states and the runtime ownership lease:

1. **sleeping → starting/running:** An authenticated enter request resolves the shared instance. The scheduler/worker claims it with an ownership lease; acquisition must be fenced by the returned epoch.
2. **running:** At least one valid active/suspended session exists, or the instance is inside its post-session grace period. Worker renews its owner lease while it is responsible for the instance.
3. **running → sleep candidate:** No valid session lease remains. Record/observe the no-presence time; do not sleep on a single transient event.
4. **draining:** Stop accepting new simulation work for the old epoch, flush durable state/checkpoint work, and finish or reject in-flight authoritative writes.
5. **sleeping:** In one transaction, lock the instance row, re-check that no valid session lease exists, verify the exact owner+epoch and lease, persist the final checkpoint/state, advance the epoch, clear runtime ownership and mark the instance sleeping. A new enter racing this transaction must either prevent sleep or reactivate the sleeping instance; it must never attach to a stale worker.
6. **recovery:** If a worker dies, lease expiry permits a successor to acquire a higher epoch. The successor hydrates authoritative state/snapshot before accepting writes. Old-epoch writes must fail.

The first implementation should use a configurable 120-second post-presence grace after the last valid persisted session lease expires. This is separate from the 90-second session lease and therefore gives a typical ungraceful disconnect roughly 3.5 minutes before sleep. Explicit leave can start the grace immediately. Make the grace configurable; do not hard-code a user-facing billing promise to it.

## 5. Concurrency and data safety requirements

- Presence check, instance-row lock, final state/checkpoint persistence, ownership verification and sleep transition must be serialized in one PostgreSQL transaction.
- Every authoritative Runtime Worker write must call the existing transaction-scoped owner+epoch lease guard in the same transaction as the write.
- The sleep transition must fence the old worker by incrementing the epoch before ownership is cleared or reassigned.
- Never use process-local PresenceHub counts as the global session count; they omit sessions connected to other nodes and can be lost on restart.
- Never use PostgreSQL LISTEN/NOTIFY as a durable scheduler queue. It may wake a scanner early, but periodic database scanning is the recovery mechanism.
- A failed checkpoint or database transaction means sleep did not complete. Keep/reacquire ownership safely and retry; never report sleeping while volatile authoritative state may be lost.
- New entry racing with sleep must be covered by a row lock/conditional update and integration test.
- Multiple scheduler replicas must coordinate using PostgreSQL advisory leadership or SKIP LOCKED batches; duplicate work must remain safe even if leadership changes.

## 6. Resource and billing boundaries

Keep three meters separate:
- **Persistent storage:** immutable Scene Package bytes, user-created source projects and durable instance state.
- **Active runtime:** CPU/memory/tick budget consumed while an instance is running.
- **Delivery/network:** package and asset download bytes, plus realtime traffic.

Sleeping stops active simulation/runtime consumption; it does not delete assets or durable state and does not imply zero storage or delivery cost. Billing must not infer active usage from SL online status. Do not charge for idle time based on avatar inactivity.

## 7. Initial operational defaults

| Setting | Initial value | Meaning |
|---|---:|---|
| Persisted session lease | 90 seconds | Existing reconnect-safe world-session lease |
| Remote transient presence lease | 90 seconds | Existing cross-node in-memory presence cleanup |
| Post-presence sleep grace | 120 seconds | Additional grace after no valid persisted sessions remain |
| Scheduler scan interval | 15 seconds | Periodic fallback scan; notifications may only accelerate it |
| Runtime owner lease | Configured within existing 5-second–5-minute bounds | Fencing lease, renewed by the worker |

These are initial engineering defaults, not capacity guarantees. Tune only with reconnect tests, real Viewer behavior and measured worker startup/checkpoint latency.

## 8. Required implementation sequence

1. Land and review runtime ownership lease/epoch fencing first.
2. Add a SQL query for due-to-sleep candidates using persisted session leases, not PresenceHub memory.
3. Add an idempotent lifecycle controller with bounded batches and configurable grace/scan intervals.
4. Implement draining/checkpoint and the transactionally fenced sleep transition.
5. Add enter-vs-sleep race tests, multi-node scheduler tests, stale-epoch write rejection, worker-crash takeover and resume-within-grace tests.
6. Add metrics for active sessions, running/sleeping instances, worker lease takeovers, sleep failures, checkpoint duration and runtime CPU/memory. Avoid user-identifying labels.
7. Only after the worker actually starts/stops simulation should the roadmap mark automatic runtime sleep as implemented.

## 9. Explicit non-goals

- Do not create one OS process/container per Scene or per user.
- Do not treat SL login/logout as InRealm presence.
- Do not use mouse/keyboard inactivity to remove a user from a social room.
- Do not sleep public spaces while any valid session is present.
- Do not pause durable event retention or delete Scene Packages when an instance sleeps.
- Do not introduce Redis or a message broker just to implement the first lifecycle scheduler; PostgreSQL is the source of truth.
