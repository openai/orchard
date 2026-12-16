# UID-bound VM operations

A VM name can be reused after deletion. Callers that persist a VM identity must
retain both its name and controller-assigned `uid`, then use these endpoints:

| Operation | Endpoint |
| --- | --- |
| Execute or reconnect | `GET /v1/vms/:name/uid/:uid/exec` (WebSocket) |
| Delete | `DELETE /v1/vms/:name/uid/:uid` |

Exec accepts the same query parameters as `/v1/vms/:name/exec`. The expected UID
is a path component, not an optional query parameter: controllers without these
routes reject the operation instead of silently executing a name-only request.
Callers must not fall back to the legacy routes on errors.

The Go SDK exposes `VMs().DeleteWithUID(ctx, name, expectedUID)` and
`VMs().ExecSession(ctx, name, ExecSessionOptions{ExpectedUID: expectedUID, ...})`.
`DeleteWithUID` rejects an empty UID. Both SDK methods reject malformed nonempty
UUIDs before constructing a URL, including path traversal segments. Empty `ExecSessionOptions.ExpectedUID`
retains the legacy name-only API; callers requiring identity binding must reject
missing identities before invoking it.

A different current UID returns HTTP 412; a missing name returns HTTP 404. Delete
compares the UID inside the same store transaction that removes the VM and its
events. Exec compares the UID in each startup-poll snapshot, then retains that
resolved VM's UID for SSH client caching and worker dispatch. Reconnectable
session keys include the resolved UID, so a session ID cannot reconnect to or
remove a same-name replacement's session. Reconnect now also requires the named
VM to exist and be running, including for legacy clients.

Workers already resolve forwarded requests by UID and delete VM objects by their
UID-containing on-disk names; this change requires a controller upgrade, without
a worker protocol change. Tart guest-agent transport additionally binds the
physical dial target to that on-disk identity. Ordinary network transport uses
the VM's resolved IP and does not provide this physical destination guarantee if
addresses are reused. Existing commands accepted for the old incarnation may
continue there after its name is deleted; deletion is not an execution-revocation
barrier.
