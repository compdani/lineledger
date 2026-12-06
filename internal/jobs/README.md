# Durable work

Call `jobs.Enqueue(txApp, jobs.Job, jobs.Intent{...})` to queue internal work
or pass `jobs.Outbox` to record an outbound effect. Use the caller's existing
PocketBase transaction so the business mutation and its intent commit together.
Choose a stable, non-secret dedupe key scoped to the operation and tenant.
Repeating the same key returns the original record. Reusing it with different
content is an error. Pending legacy ledger events and QuickBooks replay jobs
retain their existing ownership.

Call `jobs.Receive(txApp, jobs.Intent{...})` for an ingress event after verifying
the provider signature. In the same transaction, enqueue the processor only when
the receipt is new. Use a provider-qualified event key and the authenticated
tenant ID. Store only the payload fields the processor needs.

Handlers registered in the worker receive a lease. Use
`lease.Transaction(fn)` for idempotent business mutations and pass the
resulting transaction app to other services. For external effects, use the
dedupe key as the provider idempotency key when supported. For SMTP and other
providers that cannot deduplicate a retry, call `lease.BeginDelivery()` before
sending outside the database transaction. Save the provider outcome using
`lease.RecordDelivery()` as soon as it is known. Leases that expire after
delivery begins and before a receipt is recorded require operator review.
