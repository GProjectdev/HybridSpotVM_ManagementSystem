# TrainingRun framework (v8.0)

Run owns initial placement and policy decisions. It creates immutable Transition
intent and persists a UID-bound execution handoff. Transition then owns replacement
capacity, checkpoint/restore, placement, target permissions, progress and retirement.
Capacity executes the requested VM lifecycle through the existing provider.

See [component and CRD reference](../../docs/reference/components-and-crds.md#ownership)
and [v8.0 upgrade](../../docs/releases/v8.0.md). Upstream Karmada is unchanged.
The default resource policy remains desai-group-v2; no policy formula changes are
part of this orchestration refactor. FluidCR and exact UID/NFS/fencing/restore
receipts remain required. Existing experiment records are retained.
