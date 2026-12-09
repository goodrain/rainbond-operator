# Retain an existing MQ during a four-component upgrade

`MQ_RETENTION_CONFIG` is an opt-in, read-only binding for an existing `rbd-mq`.
With the variable absent, installation and normal reconciliation are unchanged.
It does not persist queues, replace the broker, grant a drain exemption, or prove
that a live process survived an upgrade.

The compatible Chart exposes `mqRetention` and independent `operator.image` /
four component image overrides. See the Chart's two-phase MQ-retaining upgrade
instructions. An operator-only handoff must finish before applying the complete
component overlay. The operator Deployment uses `Recreate`; prove the old
controller Pods have actually exited and the approved new binary/image is Ready.
Do not treat a full Helm rolling update as an atomic protection boundary.

## Binding contract

The environment value is one JSON object of at most 8192 bytes, with exactly:

| Field | Meaning |
|---|---|
| `schema_version` | Integer `1` |
| `namespace` | Namespace of the original component and workloads |
| `component_uid` | Existing `rbd-mq` RbdComponent UID |
| `deployment_uid` | Existing `rbd-mq` Deployment UID |
| `service_uid` | Existing `rbd-mq` Service UID |
| `container_name` | Actual broker container name in the original Deployment |
| `image` | Exact original workload image string, including its registry/tag/digest |
| `spec_sha256` | SHA256 of compact Go JSON encoding of the actual raw component `spec` |

Helm computes the last field using `sha256sum(toJson(componentSpec))`. The
Operator reads the actual API object as unstructured data and hashes that entire
raw spec using `encoding/json.Marshal`, including unknown, zero, false and null
fields. It does not hash a typed projection or normalize an image reference.
Captured CR aliases may differ from the workload spelling; both remain intact.
An image containing a full `@sha256` reference is supported without appending a
repository or version. Duplicate/unknown JSON fields, differently cased aliases such as `Namespace`
or `Image`, and malformed bindings fail closed. Keys are accepted only in their
exact eight canonical spellings; they are never normalized before acceptance. A bound component UID seen in a different namespace also fails closed.

A valid binding requires the original component, Deployment and Service to exist,
match their UIDs, and not be deleting. The Deployment must declare running
replicas, a nonempty selector, and the named container with the exact image.
Changed raw spec or missing resources cannot fall back to broker creation.
Other namespaces with different component identities keep their normal path.

The startup reconcile trigger also checks retention before writing any MQ
metadata or spec. A malformed declaration cannot first modify the CR and rely
on a later handler refusal. Normal startup triggers use metadata-only merge
patches, preserving unknown and explicit empty spec fields; their ordinary
version/time annotation behavior remains.

When valid, the MQ handler returns no managed resources. The generic controller
therefore performs no MQ Deployment/Service create, update, patch or delete,
including its usual critical-resource defaults, tolerations and owner-reference
updates. Status uses the retained Deployment's actual selector and replicas.
Custom sidecars, template annotations, ownership, Service and replica settings
are not regenerated. This does not stop an external controller or Kubernetes
from changing/restarting a workload; live verification must detect that.

## Upgrade and evidence requirements

Keep the complete original RbdComponent spec and permitted metadata in protected
private values files (`umask 077`) outside AI-readable workspaces. Never paste
raw environment/configuration or credentials into logs, chats or evidence. The
Operator environment carries only binding identities and a hash, not the spec.
Evidence should record hashes, redacted differences and identity comparisons.
Do not use the synthetic `testdata` fixture as installation data or provenance.

During phase 1, keep the existing `Cluster.installVersion`, apply only the
reviewed Operator Deployment, and verify the already-upgraded four component
image references do not revert. Their existing `RbdComponent.spec.image` values
remain authoritative. During phase 2, retain the same operator/binding/four
immutable overrides while applying the target cluster version. Source tests
cover both cluster-version values; server dry-run and actual post-reconcile
image/imageID observations remain mandatory for the real installation.

Before and after each phase, compare complete MQ spec/template, metadata and
ownership, component/Deployment/Service UIDs, replica counts, ReplicaSet lineage,
Pod UID, container ID/imageID, start time and restart count. Also collect actual
business queue/source-build/push/pull/HTTP results. An unchanged image alone does
not establish that the original in-memory broker process survived.

All possible MQ writers must participate in the reviewed lifecycle. If an old
release owns additional MQ objects, a custom controller is still active, the
Chart/CRD would prune the capture, or the dry-run proposes a change/deletion,
stop and retain the compatible custom lifecycle. Do not weaken fingerprints,
clear the binding, or roll back to a controller that ignores it to pass a gate.
Stock 6.12 maintenance paths without trustworthy legacy drain evidence remain
blocked; this mode does not invent that evidence.

No cluster was installed or upgraded by the source regression tests. Actual
server dry-run, old-controller exit and retained-process/business evidence are
separate acceptance requirements.
